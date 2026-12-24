//go:build unix

package skilltest

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// StopWithChildren makes a stop reach what the agent started too: a server or a test would go on without
// its parent.
func StopWithChildren(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		// A program that the group starts at this moment can miss the signal, and hold the output open until the kill.
		time.AfterFunc(300*time.Millisecond, func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) })
		time.AfterFunc(5*time.Second, func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
		return err
	}
	cmd.WaitDelay = 10 * time.Second
}

// StopRest stops what a run left behind when it came to its end.
func StopRest(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// lockFile takes a file for this process alone. When another one has it, the error is ErrBusy.
func lockFile(file *os.File) error {
	err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) //nolint:gosec // G115: a small number.
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return ErrBusy
	}
	return err
}

// unlockFile gives a file free and closes it. Closing alone is not enough: a program that starts in another part of
// this process has the file for a moment too, and the lock with it.
func unlockFile(file *os.File) error {
	return errors.Join(syscall.Flock(int(file.Fd()), syscall.LOCK_UN), file.Close()) //nolint:gosec // G115: as above.
}
