package whole

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/folder"
)

// maxLine is the longest line that is read. A longer one counts as skipped.
const maxLine = 64 << 20

// ReadLines passes each record of a file with a JSON object in each line to take, which returns the type of
// a record that it does not know, or "". A field of another type than the reader expects stays empty.
func ReadLines[T any](s *Session, name string, take func(*T) (unknown string)) error {
	return readLines(s, name, func(record *T) (string, bool) { return take(record), false })
}

// LookFor passes the records of a file to found until it returns true, for a reader that needs only a part.
func LookFor[T any](name string, found func(*T) bool) error {
	return readLines(&Session{}, name, func(record *T) (string, bool) { return "", found(record) })
}

func readLines[T any](s *Session, name string, take func(*T) (unknown string, done bool)) error {
	file, err := os.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	lines := bufio.NewReaderSize(file, 64<<10)
	for {
		line, err := lines.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			return nil // The agent has not written the rest of the last line yet.
		}
		if err != nil {
			return fmt.Errorf("read a history file: %w", err)
		}
		if len(line) == 1 {
			continue
		}
		record := new(T)
		err = json.Unmarshal(line, record)
		var wrongType *json.UnmarshalTypeError
		switch {
		case len(line) > maxLine, err != nil && !errors.As(err, &wrongType), wrongType != nil && wrongType.Field == "":
			s.Skipped++
			continue
		case wrongType != nil:
			s.Unknown(agentlog.MissingField, wrongType.Field)
		}
		s.Records++
		unknown, done := take(record)
		if unknown != "" {
			s.Unknown(agentlog.RecordType, unknown)
		} else {
			s.Known++
		}
		if done {
			return nil
		}
	}
}

// Tree is a history in a tree of folders, for the History of an agent to embed.
type Tree struct {
	Root string
	// Find returns the sessions that a look finds. Their Path, Size and ModTime can be those of anything
	// that changes with the session.
	Find func(look *folder.Look) []agentlog.File

	mu            sync.Mutex
	last, counted folder.Seen
	files         map[string]agentlog.File
}

// Newest leaves one file of each session: an agent can have written a session again in another place.
func Newest(files []agentlog.File) []agentlog.File {
	at := map[string]int{}
	kept := files[:0]
	for i := range files {
		id := files[i].Source.SessionID
		j, ok := at[id]
		switch {
		case !ok:
			at[id] = len(kept)
			kept = append(kept, files[i])
		case files[i].ModTime.After(kept[j].ModTime):
			kept[j] = files[i]
		}
	}
	return kept
}

// Folder implements agentlog.History.
func (f *Tree) Folder() string { return f.Root }

// Count implements agentlog.History.
func (f *Tree) Count() (files int, bytes int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	look := &folder.Look{Root: f.Root, Last: f.counted}
	found := f.Find(look)
	f.counted = look.Now
	for i := range found {
		bytes += found[i].Size
	}
	return len(found), bytes
}

// Files implements agentlog.History.
func (f *Tree) Files(all bool) ([]agentlog.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	look := &folder.Look{Root: f.Root, All: all, Last: f.last}
	found := f.Find(look)
	f.last, f.files = look.Now, make(map[string]agentlog.File, len(found))
	for i := range found {
		f.files[found[i].Path] = found[i]
	}
	return found, look.Err()
}

// Packed returns a session as the open file that the last look found at this path.
func (f *Tree) Packed(path string, s *Session) (folder.File, error) {
	f.mu.Lock()
	file := f.files[path]
	f.mu.Unlock()
	return NewFile(s, file.Size, file.ModTime)
}
