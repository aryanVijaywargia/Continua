package shim

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

// readProcess reads /proc/<pid>/stat (proc_pid_stat(5)). The start is the time since the
// machine started: the kernel keeps that one, and it does not change with the clock.
func readProcess(pid int) (process, error) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return process{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	return parseStat(stat)
}

// parseStat reads the state, the parent and the start, which are fields 3, 4 and 22. Field 2
// is the name of the program in parentheses, and can have spaces and parentheses itself.
func parseStat(stat []byte) (process, error) {
	fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
	if len(fields) < 20 {
		return process{}, fmt.Errorf("the state of a process has %d fields after its name", len(fields))
	}
	parent, err := strconv.Atoi(string(fields[1]))
	if err != nil {
		return process{}, fmt.Errorf("read the parent of a process: %w", err)
	}
	ticks, err := strconv.ParseInt(string(fields[19]), 10, 64)
	if err != nil {
		return process{}, fmt.Errorf("read the start of a process: %w", err)
	}
	// A tick is 10 ms in each Linux that Go runs on (USER_HZ is 100).
	return process{parent: parent, start: ticks * 10, stopped: string(fields[0]) == "T"}, nil
}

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
