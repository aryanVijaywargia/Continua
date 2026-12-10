package sqlitespike

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// ErrLockHeld means another process owns the workspace's engine supervisor.
var ErrLockHeld = errors.New("sqlitespike: engine supervisor lock held by another process")

// SupervisorLock is the single-owner lock per workspace (#462): an OS flock on
// a file next to the database. The OS drops it when the owner exits or is
// killed, so a lost owner never needs a lease timeout.
type SupervisorLock struct {
	f *os.File
}

// LockPath is the lock file for a database file.
func LockPath(dbPath string) string { return dbPath + ".engine.lock" }

// TryLock takes the lock without waiting. It returns ErrLockHeld, wrapped with
// the owner's pid, when another process holds it.
func TryLock(path string) (*SupervisorLock, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		owner, _ := os.ReadFile(path)
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%w (owner pid %s)", ErrLockHeld, strings.TrimSpace(string(owner)))
		}
		return nil, err
	}
	if err := f.Truncate(0); err != nil {
		_ = f.Close()
		return nil, err
	}
	if _, err := f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &SupervisorLock{f: f}, nil
}

// Unlock releases the lock.
func (l *SupervisorLock) Unlock() error {
	return errors.Join(syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN), l.f.Close())
}
