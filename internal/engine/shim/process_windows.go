package shim

import (
	"os"
	"os/exec"
)

// Windows has no SIGTERM and no process groups of this kind, so only the child itself ends,
// and at once.

func prepareProcess(*exec.Cmd) {}

func terminateGroup(p *os.Process)  { _ = p.Kill() }
func killGroup(p *os.Process)       { _ = p.Kill() }
func groupLives(_ *os.Process) bool { return false }
