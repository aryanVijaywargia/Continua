package proc

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// stoppedState is SSTOP of sys/proc.h.
const stoppedState = 4

// Read reads a process of any user. The start is the time since 1970.
func Read(pid int) (Info, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return Info{}, fmt.Errorf("read process %d: %w", pid, err)
	}
	started := info.Proc.P_starttime
	return Info{
		Parent: int(info.Eproc.Ppid), Start: started.Sec*1000 + int64(started.Usec)/1000,
		Stopped: info.Proc.P_stat == stoppedState,
	}, nil
}
