package agentlog

import "time"

// File is a stub until the reader is merged.
type File struct {
	Size    int64
	ModTime time.Time
}

// History is a stub until the reader is merged.
type History interface {
	Agent() Agent
	Folder() string
	Files(all bool) ([]File, error)
	Checked(version string) bool
}
