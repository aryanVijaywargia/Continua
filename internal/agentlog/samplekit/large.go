package samplekit

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// LargeSizes says how much WriteLarge writes.
type LargeSizes struct {
	// SessionBytes is the least size of the big session file.
	SessionBytes int
	// RequestSteps is the number of tool calls of the long request. It has as many answers.
	RequestSteps int
	// FolderFiles is the number of session files in one history folder.
	FolderFiles int
}

// DefaultLargeSizes are the sizes that the reader has to handle.
var DefaultLargeSizes = LargeSizes{SessionBytes: 128 << 20, RequestSteps: 10_000, FolderFiles: 1_500}

// LargeAnswers says what a reader must find in the files of WriteLarge.
type LargeAnswers struct {
	// BigSession, LongRequest and the sessions of the full folder are session ids.
	BigSession      string
	BigSessionSteps int
	LongRequest     string
	// LongRequestSteps has the answers and the tool calls together.
	LongRequestSteps int
	Sessions         int
}

// WriteLarge writes histories that test the limits of a reader: one very big file, one
// request with thousands of steps, and one folder with very many files.
func WriteLarge(dir string, sizes LargeSizes) (*LargeAnswers, error) {
	b := &builder{end: DefaultEnd, answers: &Answers{}}

	big, t := b.session("a very big file", "/home/dev/projects/big-file", "main", 90*time.Hour)
	t.prompt("Print everything.")
	output := strings.Repeat("a line of output from a made-up command\n", 1_600)
	size := 0
	err := writeLines(dir, t, func() bool {
		t.answer(&answer{tokens: tokens(3, 100, 9_000, 30), calls: []call{bash("make print", output, time.Second)}})
		for _, line := range t.lines {
			size += len(line)
		}
		return size < sizes.SessionBytes
	})
	if err != nil {
		return nil, err
	}

	long, t := b.session("a very long request", "/home/dev/projects/long-request", "main", 200*time.Hour)
	t.prompt("Rename every file.")
	calls := 0
	err = writeLines(dir, t, func() bool {
		if calls == sizes.RequestSteps {
			return false
		}
		calls++
		t.answer(&answer{tokens: tokens(3, 100, 9_000, 30), calls: []call{
			bash(fmt.Sprintf("git mv page-%d.txt page-%05d.txt", calls, calls), "", 20*time.Millisecond),
		}})
		return true
	})
	if err != nil {
		return nil, err
	}

	for i := range sizes.FolderFiles {
		_, t := b.session(fmt.Sprintf("file %d of a full folder", i), "/home/dev/projects/full-folder", "main",
			300*time.Hour+time.Duration(i)*time.Minute)
		t.prompt(fmt.Sprintf("Question %d", i))
		t.answer(&answer{text: "An answer.", tokens: tokens(3, 800, 0, 12)})
		b.add(t)
	}
	if err := writeFiles(dir, b.files); err != nil {
		return nil, err
	}
	return &LargeAnswers{
		BigSession: big.ID, BigSessionSteps: len(big.Main.Steps),
		LongRequest: long.ID, LongRequestSteps: len(long.Main.Steps),
		Sessions: len(b.answers.Sessions),
	}, nil
}

// writeLines writes the lines of t and then those that each call of next adds, up to and
// with the call that returns false, so the whole file is never in memory.
func writeLines(dir string, t *transcript, next func() bool) (err error) {
	path := filepath.Join(dir, filepath.FromSlash(t.file))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create the folder of %s: %w", t.file, err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create %s: %w", t.file, err)
	}
	defer func() {
		if closeErr := f.Close(); err == nil && closeErr != nil {
			err = fmt.Errorf("close %s: %w", t.file, closeErr)
		}
	}()
	out := bufio.NewWriter(f)
	for more := true; more; {
		for _, line := range t.lines {
			if _, err := out.Write(line); err != nil {
				return fmt.Errorf("write %s: %w", t.file, err)
			}
		}
		t.lines = t.lines[:0]
		more = next()
	}
	for _, line := range t.lines {
		if _, err := out.Write(line); err != nil {
			return fmt.Errorf("write %s: %w", t.file, err)
		}
	}
	if err := out.Flush(); err != nil {
		return fmt.Errorf("write %s: %w", t.file, err)
	}
	return nil
}
