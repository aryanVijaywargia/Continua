// Package proc reads a process of this machine. A pid and a start together name a process: the
// system gives the pid of a process that ended to another one.
package proc

import "errors"

// Info is what the system knows about a process.
type Info struct {
	Parent int
	// Start is in milliseconds. Its zero is another one on each system (Read), so it can only
	// be compared.
	Start int64
	// Stopped is true while a signal has stopped the process, as Ctrl-Z does.
	Stopped bool
}

// errGone is the error of Read for a process that does not exist.
var errGone = errors.New("no such process")

// Gone reports whether the process pid that started at start ended. It is false when nothing
// tells: on a system without Read, and for a process that this one may not read.
func Gone(pid int, start int64) bool {
	info, err := Read(pid)
	if err != nil {
		return errors.Is(err, errGone)
	}
	return info.Start != start
}
