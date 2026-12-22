// Package folder looks for history files in a tree of folders, again and again, without
// listing the folders in which nothing can have changed.
package folder

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
)

// liveFor is how long after its last change a file is looked at in every round.
const liveFor = 24 * time.Hour

// Seen is what a Look found in each folder, by the path of the folder.
type Seen map[string]listing

// listing is what is in one folder.
type listing struct {
	modTime time.Time
	folders []string
	files   []agentlog.File
}

// Look is one look at the tree below Root. It takes over what the last one found where
// nothing can have changed.
type Look struct {
	Root string
	// All looks at every file. Otherwise only new files and those that changed in the last day
	// are looked at.
	All bool
	// Last is what the look before this one has in Now.
	Last, Now Seen
	// Found has the files so far.
	Found []agentlog.File
	// Failed has what could not be read. The rest of the history does not depend on it.
	Failed []error
}

// Err returns what could not be read.
func (l *Look) Err() error { return errors.Join(l.Failed...) }

// In finds the files in the folder at place that sourceOf knows by their name, and returns
// the folders in it. A new file changes the time of its folder, so an unchanged folder is not
// listed again, and only its live files are looked at.
func (l *Look) In(place []string, sourceOf func(name string) (agentlog.Source, bool)) []string {
	path := l.Path(place...)
	info, err := os.Stat(path)
	if err != nil {
		l.Fail(err)
		return nil
	}
	if !info.IsDir() {
		return nil
	}
	now, ok := l.Last[path]
	if !l.All && ok && now.modTime.Equal(info.ModTime()) {
		now.files = slices.Clone(now.files)
		for i := range now.files {
			if file := &now.files[i]; time.Since(file.ModTime) < liveFor {
				l.stat(file)
			}
		}
	} else {
		entries, err := os.ReadDir(path)
		if err != nil {
			l.Fail(err)
			return nil
		}
		now = listing{modTime: info.ModTime()}
		for _, entry := range entries {
			source, ok := sourceOf(entry.Name())
			if !ok {
				if !entry.Type().IsRegular() {
					now.folders = append(now.folders, entry.Name())
				}
				continue
			}
			file := agentlog.File{Source: source, Path: filepath.Join(path, entry.Name())}
			if l.stat(&file) {
				now.files = append(now.files, file)
			}
		}
	}
	if l.Now == nil {
		l.Now = make(Seen, len(l.Last))
	}
	l.Now[path] = now
	l.Found = append(l.Found, now.files...)
	return now.folders
}

// Path returns the path of a place below Root.
func (l *Look) Path(place ...string) string {
	return filepath.Join(append([]string{l.Root}, place...)...)
}

// stat notes the size and the time of a file. It reports false when there is no such file.
func (l *Look) stat(file *agentlog.File) bool {
	info, err := os.Stat(file.Path)
	if err != nil {
		l.Fail(err)
		return false
	}
	file.Size, file.ModTime = info.Size(), info.ModTime()
	return info.Mode().IsRegular()
}

// Fail notes an error, but not that of a file that is not there: the agents delete old ones.
func (l *Look) Fail(err error) {
	if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
		l.Failed = append(l.Failed, err)
	}
}
