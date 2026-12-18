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

// Gone reports whether the process pid that started at start ended. On a system without Read
// nothing tells, and it is false.
func Gone(pid int, start int64) bool {
	info, err := Read(pid)
	if errors.Is(err, errors.ErrUnsupported) {
		return false
	}
	return err != nil || info.Start != start
}
