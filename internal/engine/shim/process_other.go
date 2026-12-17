//go:build !windows && !linux

package shim

import (
	"os/exec"
	"syscall"
)

// prepareProcess puts the child in a process group of its own.
func prepareProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
