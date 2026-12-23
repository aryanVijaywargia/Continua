package folder

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/klauspost/compress/zstd"

	"github.com/continua-ai/continua/internal/agentlog"
)

// PackedSuffix is at the end of the name of a compressed file.
const PackedSuffix = ".zst"

const (
	// headBytes is how much of the start of a compressed file can be read again at any time.
	headBytes = 4 << 10
	// maxWindow is the most memory that the decoder may take for what it refers back to.
	maxWindow = 128 << 20
)

// File is an open history file. An agent compresses an old one, and then it does not change
// any more.
type File interface {
	io.ReaderAt
	io.Closer
	Stat() (fs.FileInfo, error)
	// Release says that nothing before offset is read again, other than the first bytes. The
	// offset can be one that was not read yet.
	Release(offset int64)
	// Packed is true for a compressed file. Offsets are those of the text in it, so they can be
	// larger than its size.
	Packed() bool
}

// Open opens a history file.
func Open(path string) (File, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(path, PackedSuffix) {
		return plain{file}, nil
	}
	decoder, err := zstd.NewReader(file, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(maxWindow))
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open a compressed history file: %w", err), file.Close())
	}
	return &packed{File: file, decoder: decoder}, nil
}

type plain struct{ *os.File }

func (plain) Release(int64) {}
func (plain) Packed() bool  { return false }

// packed unpacks a file from its start to its end and keeps what was not released yet.
type packed struct {
	*os.File
	decoder *zstd.Decoder
	head    []byte
	// data is what is kept, from the offset start on. Nothing before released is needed.
	data            []byte
	start, released int64
	ended           bool
}

func (p *packed) Packed() bool { return true }

func (p *packed) Close() error {
	p.decoder.Close()
	return p.File.Close()
}

func (p *packed) Release(offset int64) {
	p.released = max(p.released, offset)
	p.drop()
}

func (p *packed) drop() {
	n := min(p.released-p.start, int64(len(p.data)))
	if n <= 0 {
		return
	}
	p.data = p.data[:copy(p.data, p.data[n:])]
	p.start += n
}

func (p *packed) ReadAt(to []byte, offset int64) (int, error) {
	end := offset + int64(len(to))
	if err := p.unpack(end); err != nil {
		return 0, err
	}
	if end <= int64(len(p.head)) {
		return copy(to, p.head[offset:]), nil
	}
	if offset < p.start {
		return 0, errors.New("read a part of a compressed file that was released")
	}
	n := 0
	if from := offset - p.start; from < int64(len(p.data)) {
		n = copy(to, p.data[from:])
	}
	if n < len(to) {
		return n, io.EOF
	}
	return n, nil
}

// unpack reads the file up to the offset end.
func (p *packed) unpack(end int64) error {
	const step = 64 << 10
	for !p.ended && p.start+int64(len(p.data)) < end {
		if cap(p.data)-len(p.data) < step {
			p.drop()
		}
		have := len(p.data)
		if cap(p.data)-have < step {
			p.data = append(make([]byte, 0, 2*cap(p.data)+step), p.data...)
		}
		n, err := p.decoder.Read(p.data[have : have+step])
		p.data = p.data[:have+n]
		if missing := headBytes - len(p.head); missing > 0 {
			p.head = append(p.head, p.data[have:have+min(n, missing)]...)
		}
		if errors.Is(err, io.EOF) {
			p.ended = true
		} else if err != nil {
			return fmt.Errorf("unpack a history file: %w", err)
		}
	}
	return nil
}

// Opener is a History that makes its files from something else, such as the rows of a database. The
// Path of such a file means something only to the History.
type Opener interface {
	Open(path string) (File, error)
}

// OpenOf opens a file that the history listed.
func OpenOf(history agentlog.History, path string) (File, error) {
	if opener, ok := history.(Opener); ok {
		return opener.Open(path)
	}
	return Open(path)
}

// IsMade reports whether the history makes its files. Then the size of a file says nothing about what
// can be read of it, and each change can be anywhere.
func IsMade(history agentlog.History) bool {
	_, ok := history.(Opener)
	return ok
}
