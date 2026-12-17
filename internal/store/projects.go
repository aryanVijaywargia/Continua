package store

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// MaxProjectNameLength is the longest project name, in characters.
const MaxProjectNameLength = 100

// ErrInvalidProjectName wraps every reason NormalizeProjectName rejects a name.
var ErrInvalidProjectName = errors.New("invalid project name")

// ErrProjectNameTaken reports that another project already has the name.
var ErrProjectNameTaken = errors.New("store: another project has this name")

// NormalizeProjectName trims surrounding space from raw and returns the project
// name. The name must not be empty, must be valid UTF-8 without control
// characters, and must have at most MaxProjectNameLength characters.
func NormalizeProjectName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	switch {
	case name == "":
		return "", fmt.Errorf("%w: the name is empty", ErrInvalidProjectName)
	case !utf8.ValidString(name):
		return "", fmt.Errorf("%w: the name is not valid UTF-8", ErrInvalidProjectName)
	case strings.ContainsFunc(name, unicode.IsControl):
		return "", fmt.Errorf("%w: the name contains a control character", ErrInvalidProjectName)
	case utf8.RuneCountInString(name) > MaxProjectNameLength:
		return "", fmt.Errorf("%w: the name has more than %d characters", ErrInvalidProjectName, MaxProjectNameLength)
	}
	return name, nil
}

// LastTraceAt converts the last_trace_at column of the ListProjects queries, which
// holds the Unix epoch for a project with no trace, to Project.LastTraceAt.
func LastTraceAt(t time.Time) *time.Time {
	if !t.After(time.Unix(0, 0)) {
		return nil
	}
	t = t.UTC()
	return &t
}
