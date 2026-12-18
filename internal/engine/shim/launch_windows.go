package shim

import (
	"os"
	"syscall"
)

// Windows sends Ctrl-C to each process of the console, and has no job control.
var (
	launchSignals = []os.Signal{os.Interrupt}
	changeSignals []os.Signal
)

func sentToGroup(syscall.Signal) bool { return true }
func stopWith(int)                    {}
func endWith(sig syscall.Signal) int  { return 128 + int(sig) }
