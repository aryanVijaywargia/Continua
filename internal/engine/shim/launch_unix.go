//go:build !windows

package shim

import (
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/aryanvijaywargia/continua/internal/engine/proc"
)

var (
	// launchSignals are the signals that Launch passes on.
	launchSignals = []os.Signal{
		syscall.SIGINT, syscall.SIGQUIT, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGUSR1, syscall.SIGUSR2, syscall.SIGCONT,
	}
	// changeSignals come when the command stops or ends.
	changeSignals = []os.Signal{syscall.SIGCHLD}
	// continueSignal wakes this process after it stopped with the command.
	continueSignal os.Signal = syscall.SIGCONT
)

// sentToGroup reports whether the command got the signal too. The terminal sends the signal
// of Ctrl-C and of Ctrl-\ to each process of the group in the foreground.
//
// Go does not say who sent a signal, so two cases are wrong. A SIGINT or SIGQUIT that somebody
// sends to this process alone, with kill, while it is in the foreground of a terminal, does
// not reach the command. A signal that somebody sends to the whole group, with kill -- -<pgid>,
// reaches the command twice. Most programs end at the first SIGTERM.
func sentToGroup(sig syscall.Signal) bool {
	if sig != syscall.SIGINT && sig != syscall.SIGQUIT {
		return false
	}
	terminal, err := unix.Open("/dev/tty", unix.O_RDONLY|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return false // no terminal controls this process
	}
	defer func() { _ = unix.Close(terminal) }()
	group, err := unix.IoctlGetInt(terminal, unix.TIOCGPGRP)
	return err == nil && group == unix.Getpgrp()
}

// stopWith stops this process when the command has stopped itself, as an editor or an agent
// does for Ctrl-Z, and reports whether it did. A shell waits for this process, and would not
// see otherwise that the job stopped. When the job goes on, so does this process, and passes
// the SIGCONT on.
//
// Ctrl-Z can also stop both. Then this process goes on with the command, and finds only the
// old news that the command stopped.
//
// `fg` sends a SIGCONT to both, and this process passes its own on a moment later. So a command
// that stops itself right after `fg` can go on at once, and the user has to stop it again.
func stopWith(pid int) bool {
	for range 2 {
		if p, err := proc.Read(pid); err != nil || !p.Stopped {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = unix.Kill(unix.Getpid(), unix.SIGSTOP)
	return true
}

// endWith returns the exit code after a signal ended the command. When the signal asked it to
// end, this process ends by it too: a shell ends a script after Ctrl-C only when the program
// that it waits for died of it.
func endWith(sig syscall.Signal) int {
	if sig == syscall.SIGINT || sig == syscall.SIGTERM || sig == syscall.SIGHUP { // Go writes a crash report for SIGQUIT
		signal.Reset(sig)
		_ = unix.Kill(unix.Getpid(), sig)
		time.Sleep(time.Second) // the signal ends the process before that, unless it is blocked
	}
	return 128 + int(sig)
}
