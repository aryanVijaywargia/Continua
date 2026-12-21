// Package filelock takes locks on files, for one holder across processes and in one process.
// The OS drops a lock when the holder's process exits, so a crashed holder leaves nothing to
// expire.
package filelock

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
)

// ErrLocked reports that another open file holds a lock that a caller did not wait for.
var ErrLocked = errors.New("the lock is held by another open file")

// Lock opens path, and creates it, and takes its lock. It returns at once when no
// other open file holds the lock; otherwise it waits until the kernel hands the lock
// over, or until ctx ends. Each call opens the file anew, so a wait that ctx abandoned
// holds its own open file and releases only its own lock.
func Lock(ctx context.Context, path string) (unlock func(), err error) {
	unlock, err = TryLock(path)
	if !errors.Is(err, ErrLocked) {
		return unlock, err
	}

	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	locked := make(chan error, 1)
	// Ends when the lock is free; nothing else touches f until it has.
	go func() { locked <- lockFile(f, true) }()
	select {
	case err := <-locked:
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		return sync.OnceFunc(func() { release(f) }), nil
	case <-ctx.Done():
		// Releases the lock if the abandoned wait takes it.
		go func() {
			if <-locked == nil {
				release(f)
				return
			}
			_ = f.Close()
		}()
		return nil, fmt.Errorf("wait for the lock: %w", ctx.Err())
	}
}

// TryLock opens path, and creates it, and takes its lock without waiting. It fails
// with ErrLocked when another open file holds the lock.
func TryLock(path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	if err := lockFile(f, false); err != nil {
		_ = f.Close()
		return nil, err
	}
	return sync.OnceFunc(func() { release(f) }), nil
}

// release releases the lock on f and closes it. Closing alone releases a flock;
// the explicit unlock also releases a Windows lock at once.
func release(f *os.File) {
	if err := errors.Join(unlockFile(f), f.Close()); err != nil {
		slog.Warn("file_unlock_failed", "path", f.Name(), "err", err)
	}
}
