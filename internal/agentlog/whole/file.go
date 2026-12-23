package whole

import (
	"bytes"
	"io/fs"
	"time"

	"github.com/continua-ai/continua/internal/agentlog/folder"
)

// file is the made-up file of a Session.
type file struct {
	*bytes.Reader
	info info
}

var _ folder.File = (*file)(nil)

// NewFile returns a session as an open file. size and modTime are those that the History lists.
func NewFile(s *Session, size int64, modTime time.Time) (folder.File, error) {
	data, err := s.Encode()
	if err != nil {
		return nil, err
	}
	return &file{Reader: bytes.NewReader(data), info: info{size, modTime}}, nil
}

func (f *file) Close() error               { return nil }
func (f *file) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *file) Release(int64)              {}

// Packed is true: like a compressed file it does not change, its size says nothing about the offsets, and
// its rows go into the store in one transaction.
func (f *file) Packed() bool { return true }

type info struct {
	size    int64
	modTime time.Time
}

func (i info) Name() string       { return "session" }
func (i info) Size() int64        { return i.size }
func (i info) Mode() fs.FileMode  { return 0o600 }
func (i info) ModTime() time.Time { return i.modTime }
func (i info) IsDir() bool        { return false }
func (i info) Sys() any           { return nil }
