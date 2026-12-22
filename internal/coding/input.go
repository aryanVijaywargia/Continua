package coding

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/folder"
)

const (
	// batchBytes is how much of a file is read before its rows are stored.
	batchBytes = 4 << 20
	// maxLine is the longest line that is read. A longer one counts as skipped.
	maxLine = 64 << 20
	// printBytes is how much of the start and of the end of the part that was read is in a
	// Position's Fingerprint.
	printBytes = 4 << 10
)

// errRewritten reports that the agent wrote a file again while it was read.
var errRewritten = errors.New("coding: the history file was written again meanwhile")

// input is an open history file. An agent can add to it while it is read, so only lines that
// end count.
type input struct {
	file folder.File
	// offset is the end of the last line that was read, and print the Fingerprint of the file
	// there. ended is true when no complete line comes after it.
	offset int64
	print  string
	ended  bool
	// to has what does not change from part to part.
	to Position
	// data has the lines of the current part.
	data []byte
}

// part is what a reader found between two offsets.
type part struct {
	batch *agentlog.Batch
	from  int64
	to    Position
}

func (p *part) apply(u *Update) error { return u.Apply(p.batch, p.from, &p.to) }

func newInput(file folder.File, readerVersion int) (*input, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	in := &input{file: file, to: Position{
		Size: info.Size(), ModTime: info.ModTime().Truncate(time.Microsecond), ReaderVersion: readerVersion,
	}}
	in.print, err = in.fingerprint(0)
	return in, err
}

// goOn moves to a position that was reached before. It reports false, and stays at the start,
// when the file no longer has what was read of it.
func (in *input) goOn(position *Position) bool {
	if position.ReaderVersion != in.to.ReaderVersion || !in.file.Packed() && in.to.Size < position.Offset {
		return false
	}
	in.file.Release(position.Offset - printBytes)
	if now, err := in.fingerprint(position.Offset); err != nil || now != position.Fingerprint {
		return false
	}
	in.offset, in.print = position.Offset, position.Fingerprint
	return true
}

// next reads some lines, about batchBytes, and returns what the reader finds in them. It
// fails with errRewritten when the file changed otherwise than at its end.
func (in *input) next(ctx context.Context, reader agentlog.Reader) (*part, error) {
	from, before := in.offset, in.print
	skipped, err := in.read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read a history file: %w", err)
	}
	if skipped {
		reader.Line(nil)
	}
	for line := range bytes.Lines(in.data) {
		if len(bytes.TrimSpace(line)) > 0 {
			reader.Line(line)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p := &part{from: from, to: in.to}
	if p.batch, p.to.ReaderState, err = reader.Batch(); err != nil {
		return nil, err
	}
	// First the new fingerprint, then the comparison: a change after them shows the next time.
	if in.print, err = in.fingerprint(in.offset); err != nil {
		return nil, err
	}
	if err := in.verify(from, before); err != nil {
		return nil, err
	}
	in.file.Release(in.offset - printBytes)
	p.to.Offset, p.to.Fingerprint = in.offset, in.print
	return p, nil
}

// read reads the lines after offset into data, and moves offset behind them. Of a line that is
// too long it reports only that there was one.
func (in *input) read(ctx context.Context) (skipped bool, err error) {
	in.data = in.data[:0]
	size := batchBytes
	if !in.file.Packed() {
		size = int(min(batchBytes, max(in.to.Size-in.offset+1, 64<<10))) // Most files are short.
	}
	for ; ; size = min(2*size, maxLine) {
		start := len(in.data)
		in.data = slices.Grow(in.data, size-start)[:size]
		n, err := in.file.ReadAt(in.data[start:], in.offset+int64(start))
		in.data = in.data[:start+n]
		if err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		end := bytes.LastIndexByte(in.data[start:], '\n')
		if in.ended = err != nil; in.ended || end >= 0 {
			// The agent has not written the rest of the last line yet, or the next part has it.
			if end < 0 {
				in.data = in.data[:0]
			} else {
				in.data = in.data[:start+end+1]
			}
			in.offset += int64(len(in.data))
			return false, nil
		}
		if size == maxLine {
			break
		}
	}
	chunk := in.data[:batchBytes]
	at := in.offset + int64(len(in.data))
	in.data = nil
	for ; ; at += batchBytes {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		in.file.Release(at - printBytes)
		n, err := in.file.ReadAt(chunk, at)
		if end := bytes.IndexByte(chunk[:n], '\n'); end >= 0 {
			in.offset = at + int64(end) + 1
			return true, nil
		}
		if errors.Is(err, io.EOF) {
			in.ended = true
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
}

// verify reports whether the file still has the part after from as it was read, and before
// from what the fingerprint says. A compressed file does not change.
func (in *input) verify(from int64, before string) error {
	if in.file.Packed() {
		return nil
	}
	if now, err := in.fingerprint(from); err != nil || now != before {
		return errors.Join(errRewritten, err)
	}
	var chunk [64 << 10]byte
	for start := 0; start < len(in.data); start += len(chunk) {
		want := in.data[start:min(start+len(chunk), len(in.data))]
		n, err := in.file.ReadAt(chunk[:len(want)], from+int64(start))
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("read a history file: %w", err)
		}
		if !bytes.Equal(want, chunk[:n]) {
			return errRewritten
		}
	}
	return nil
}

// fingerprint returns a hash of the bytes at the start of the file and before offset.
func (in *input) fingerprint(offset int64) (string, error) {
	size := min(offset, printBytes)
	data := make([]byte, 2*size)
	for i, at := range []int64{0, offset - size} {
		if _, err := in.file.ReadAt(data[int64(i)*size:int64(i+1)*size], at); err != nil {
			if errors.Is(err, io.EOF) {
				return "", errRewritten
			}
			return "", fmt.Errorf("read a history file: %w", err)
		}
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16]), nil
}
