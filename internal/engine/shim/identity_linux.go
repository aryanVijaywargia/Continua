package shim

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// stdio names the pipe or the socket that a process has at fd (proc_pid_fd(5)). It is the same
// text in each process that inherited it, and "" for a terminal, a file or nothing. Only the
// user of a process can read it, and a process that does not exist is an error.
func stdio(pid, fd int) (string, error) {
	target, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/%d", pid, fd))
	if errors.Is(err, fs.ErrNotExist) {
		_, err = os.Stat(fmt.Sprintf("/proc/%d/fd", pid)) // nil when only the fd is not open
	}
	if err != nil {
		return "", fmt.Errorf("read fd %d of process %d: %w", fd, pid, err)
	}
	if strings.HasPrefix(target, "pipe:[") || strings.HasPrefix(target, "socket:[") {
		return target, nil
	}
	return "", nil
}

// bootID is another one after each start of the machine, and in each container: it has pids of
// its own.
func bootID() (string, error) {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", fmt.Errorf("read the id of the boot: %w", err)
	}
	pids, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return "", fmt.Errorf("read the namespace of the pids: %w", err)
	}
	return string(bytes.TrimSpace(boot)) + " " + pids, nil
}
