package shim

import (
	contract "github.com/continua-ai/continua/contracts/generated/go"
)

// maxAncestors is how many processes continua accepts.
const maxAncestors = 64

// process is what the system knows about a process. Its pid and start together name it: the
// system gives the pid of a process that ended to another one.
type process struct {
	parent int
	// start is in milliseconds. Its zero is another one on each system (readProcess), so it
	// can only be compared.
	start int64
	// stopped is true while a signal has stopped the process, as Ctrl-Z does.
	stopped bool
}

// ancestors returns the processes that started the process pid, parent first. It has only
// their pids and start times, and it is empty on a system without readProcess.
func ancestors(pid int) []contract.ProcessIdentity {
	chain := []contract.ProcessIdentity{}
	child, err := readProcess(pid)
	for err == nil && child.parent > 0 && len(chain) < maxAncestors {
		var parent process
		parent, err = readProcess(child.parent)
		if err != nil || parent.start > child.start {
			break // the parent ended, and another process can have its pid
		}
		chain = append(chain, contract.ProcessIdentity{Pid: int64(child.parent), StartTime: parent.start})
		child = parent
	}
	return chain
}
