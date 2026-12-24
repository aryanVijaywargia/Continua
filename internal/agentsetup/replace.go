package agentsetup

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf8"
)

// Replacement is a file with another text.
type Replacement struct {
	File string `json:"file"`
	// Project is the folder that the file has to be in, or "" for a file of the user.
	Project string `json:"project,omitempty"`
	// Before is the text that the file has now, or nil when it is not there. After is nil to take a file away,
	// which is only for one that a Replacement made.
	Before *string `json:"before"`
	After  *string `json:"after"`
	// Like is a file with the rights that a new one gets.
	Like string `json:"like,omitempty"`
}

// Back is the replacement that undoes this one.
func (r *Replacement) Back() Replacement {
	return Replacement{File: r.File, Project: r.Project, Before: r.After, After: r.Before}
}

// ReplaceAll writes all these files, or none. When one of them has another text than Before, it changes nothing and
// returns ErrChanged. A file that has the new text already is done.
func ReplaceAll(files []Replacement) error {
	files = slices.DeleteFunc(slices.Clone(files), func(r Replacement) bool { return r.IsDone() })
	for i := range files {
		if err := files[i].check(); err != nil {
			return err
		}
	}
	for i := range files {
		if err := files[i].write(); err != nil {
			errs := []error{err}
			for j := range slices.Backward(files[:i]) {
				back := files[j].Back()
				errs = append(errs, back.write())
			}
			return errors.Join(errs...)
		}
	}
	return nil
}

// IsInside reports whether path is in the folder also after all links.
func IsInside(folder, path string) bool {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	if folder, err = filepath.EvalSymlinks(folder); err != nil {
		return false
	}
	rel, err := filepath.Rel(folder, target)
	return err == nil && filepath.IsLocal(rel)
}

// removeEmpty removes a folder with nothing in it. A link to a folder is a file of the user.
func removeEmpty(folder string) {
	if info, err := os.Lstat(folder); err == nil && info.IsDir() {
		_ = os.Remove(folder)
	}
}

// IsDone reports whether the file has the new text already.
func (r *Replacement) IsDone() bool {
	info, err := os.Lstat(r.File)
	if err != nil {
		return r.After == nil && errors.Is(err, fs.ErrNotExist)
	}
	if r.After == nil || !info.Mode().IsRegular() {
		return false
	}
	now, err := readAgain(r.File)
	return err == nil && now != nil && string(now) == *r.After
}

// Try reports why the file could not get the new text now.
func (r *Replacement) Try() error { return r.check() }

// check compares the file with Before.
func (r *Replacement) check() error {
	if r.After != nil && (!utf8.ValidString(*r.After) || len(*r.After) > maxFile) {
		return ErrUnknownForm
	}
	place := r.File
	info, err := os.Lstat(r.File)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if r.Before != nil {
			return ErrChanged
		}
		if place, _, err = existing(filepath.Dir(r.File)); err != nil {
			return err
		}
	case err != nil:
		return err
	case r.Before == nil || !info.Mode().IsRegular():
		return ErrChanged // The caller resolved the links, so one here is new.
	}
	if r.Project != "" && !IsInside(r.Project, place) {
		return ErrOutside
	}
	if r.Before == nil {
		return nil
	}
	if info.Mode().Perm()&0o200 == 0 {
		return &fs.PathError{Op: "write", Path: r.File, Err: fs.ErrPermission}
	}
	now, err := readAgain(r.File)
	if err != nil {
		return err
	}
	if !bytes.Equal(now, []byte(*r.Before)) {
		return ErrChanged
	}
	return nil
}

// write changes the file in one step, after another look at it.
func (r *Replacement) write() (err error) {
	if err := r.check(); err != nil {
		return err
	}
	if r.After == nil {
		if err := os.Remove(r.File); err != nil {
			return err
		}
		if filepath.Base(r.File) == "SKILL.md" {
			removeEmpty(filepath.Dir(r.File)) // The folder of the skill.
		}
		return nil
	}
	mode := fs.FileMode(0o644) // A skill can be in a repository, where others read it.
	if r.Before == nil {
		if err := os.MkdirAll(filepath.Dir(r.File), 0o755); err != nil { //nolint:gosec // G301: as above.
			return err
		}
		if info, err := os.Stat(r.Like); err == nil {
			mode = info.Mode().Perm()
		}
	} else if info, err := os.Stat(r.File); err == nil {
		mode = info.Mode().Perm()
	}
	return replaceFile(r.File, []byte(*r.After), mode, r.check)
}
