//go:build !windows

package shim

import (
	"os"
	"syscall"
)

// The child leads a process group, which has the same number. A launcher such as npx or
// sh does not always end the server that it started.

func terminateGroup(p *os.Process) { _ = syscall.Kill(-p.Pid, syscall.SIGTERM) }
func killGroup(p *os.Process)      { _ = syscall.Kill(-p.Pid, syscall.SIGKILL) }

// groupLives reports whether a process of the group is left.
func groupLives(p *os.Process) bool { return syscall.Kill(-p.Pid, 0) == nil }
