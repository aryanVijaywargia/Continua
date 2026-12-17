package shim

import (
	"os/exec"
	"syscall"
)

// prepareProcess puts the child in a process group of its own. When the shim is killed, the
// kernel terminates the child. No other system does that for the shim: there a killed shim
// only closes the input of the child.
func prepareProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
}
