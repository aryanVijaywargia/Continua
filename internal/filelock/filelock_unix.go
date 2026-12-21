//go:build !windows

package filelock

import (
	"errors"
	"os"
	"syscall"
)

// lockFile takes an exclusive flock on f. With wait false it fails with ErrLocked at
// once when another open file holds the lock; with wait true it blocks until the lock
// is free. A flock belongs to the open file, so two opens of one path conflict in one
// process as well as across processes, and the OS drops the lock when the process
// exits.
func lockFile(f *os.File, wait bool) error {
	how := syscall.LOCK_EX
	if !wait {
		how |= syscall.LOCK_NB
	}
	for {
		err := syscall.Flock(int(f.Fd()), how)
		switch {
		case errors.Is(err, syscall.EINTR):
			continue
		case errors.Is(err, syscall.EWOULDBLOCK):
			return ErrLocked
		}
		return err
	}
}

func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
