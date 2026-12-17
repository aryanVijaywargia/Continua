package shim

import (
	"encoding/binary"
	"errors"
	"fmt"
	"unsafe"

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

// pidFDInfo is PROC_PIDFDINFO of proc_info(2), which libproc calls for proc_pidfdinfo.
const pidFDInfo = 3

// fdKinds are the pipes and the sockets of sys/proc_info.h: the flavor of the call, and the
// size of its struct. The handle of the pipe or of the socket comes after a proc_fileinfo and a
// vinfo_stat, at handleOffset.
var fdKinds = []struct {
	name         string
	flavor, size int
}{{"pipe", 6, 184}, {"socket", 3, 792}}

const handleOffset = 160

// stdio names the pipe or the socket that a process has at fd. It is the same text in each
// process that inherited it, and "" for a terminal, a file or nothing. Only the user of a
// process can read it.
func stdio(pid, fd int) (string, error) {
	for _, kind := range fdKinds {
		info := make([]byte, kind.size)
		n, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, pidFDInfo, uintptr(pid), uintptr(kind.flavor), uintptr(fd), //nolint:staticcheck // libproc makes this call, and x/sys/unix has no wrapper of it
			uintptr(unsafe.Pointer(&info[0])), uintptr(kind.size)) //nolint:gosec // the kernel fills info
		switch {
		case errno == 0 && int(n) == kind.size:
			return fmt.Sprintf("%s:%x", kind.name, binary.NativeEndian.Uint64(info[handleOffset:])), nil
		case errno == 0:
			return "", fmt.Errorf("read fd %d of process %d: got %d bytes", fd, pid, n)
		case !errors.Is(errno, unix.EBADF) && !errors.Is(errno, unix.ENOTSOCK):
			return "", fmt.Errorf("read fd %d of process %d: %w", fd, pid, errno)
		}
	}
	return "", nil
}

// bootID is another one after each start of the machine.
func bootID() (string, error) {
	id, err := unix.Sysctl("kern.bootsessionuuid")
	if err != nil {
		return "", fmt.Errorf("read the id of the boot: %w", err)
	}
	return id, nil
}
