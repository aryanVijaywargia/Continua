package shim

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// stoppedState is SSTOP of sys/proc.h.
const stoppedState = 4

// readProcess reads a process of any user. The start is the time since 1970.
func readProcess(pid int) (process, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return process{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	started := info.Proc.P_starttime
	return process{
		parent: int(info.Eproc.Ppid), start: started.Sec*1000 + int64(started.Usec)/1000,
		stopped: info.Proc.P_stat == stoppedState,
	}, nil
}
