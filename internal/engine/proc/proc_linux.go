package proc

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
)

// Read reads /proc/<pid>/stat (proc_pid_stat(5)). The start is the time since the machine
// started: the kernel keeps that one, and it does not change with the clock.
func Read(pid int) (Info, error) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return Info{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	return parseStat(stat)
}

// parseStat reads the state, the parent and the start, which are fields 3, 4 and 22. Field 2
// is the name of the program in parentheses, and can have spaces and parentheses itself.
func parseStat(stat []byte) (Info, error) {
	fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
	if len(fields) < 20 {
		return Info{}, fmt.Errorf("the state of a process has %d fields after its name", len(fields))
	}
	parent, err := strconv.Atoi(string(fields[1]))
	if err != nil {
		return Info{}, fmt.Errorf("read the parent of a process: %w", err)
	}
	ticks, err := strconv.ParseInt(string(fields[19]), 10, 64)
	if err != nil {
		return Info{}, fmt.Errorf("read the start of a process: %w", err)
	}
	// A tick is 10 ms in each Linux that Go runs on (USER_HZ is 100).
	return Info{Parent: parent, Start: ticks * 10, Stopped: string(fields[0]) == "T"}, nil
}
