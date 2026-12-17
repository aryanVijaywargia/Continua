package shim

import (
	"fmt"

	"github.com/google/uuid"

	contract "github.com/continua-ai/continua/contracts/generated/go"
	"github.com/continua-ai/continua/internal/engine/calls"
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

// findAgent finds the agent of the shim pid in its ancestors. passID names one life of the
// agent, the same for each MCP session that it opens, and group is the process that is the
// agent for sure.
//
// The agent has the other end of the pipe that is the standard input of the shim. A program
// that only starts the shim, such as sh, npx, uvx or env, has the same standard input as the
// shim. So the first process with another one is the client of the session, and its life is
// the pass.
//
// The client can be a program of the agent that each session starts again, such as a proxy.
// Nothing tells it from an agent that a script starts again when it talks to its parent. Then
// the parent is the group, and continua denies a call before it gives it a result that
// another client of the group got.
//
// A shim that cannot find its agent is a pass of its own, with the group calls.UnknownAgent.
func findAgent(pid int, chain []contract.ProcessIdentity, executorID string) (passID, group string) {
	input, err := stdio(pid, 0)
	if err != nil || input == "" {
		return executorID, calls.UnknownAgent
	}
	for other := input; ; chain = chain[1:] {
		if len(chain) == 0 {
			return executorID, calls.UnknownAgent
		}
		if other, err = stdio(int(chain[0].Pid), 0); err != nil {
			return executorID, calls.UnknownAgent
		}
		if other != input {
			break
		}
	}
	if passID, err = life(chain[0]); err != nil {
		return executorID, calls.UnknownAgent
	}
	for ; len(chain) > 0; chain = chain[1:] {
		talks, err := talksToParent(chain)
		if err != nil {
			break
		}
		if !talks {
			return passID, processName(chain[0])
		}
	}
	return passID, calls.UnknownAgent
}

// life is the pass_id of an agent process. No other process has it, also not on another
// machine, and nobody reads the process in it.
func life(p contract.ProcessIdentity) (string, error) {
	boot, err := bootID()
	if err != nil {
		return "", err
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(boot+" "+processName(p))).String(), nil
}

// processName is unique while the machine runs.
func processName(p contract.ProcessIdentity) string {
	return fmt.Sprintf("%d-%d", p.Pid, p.StartTime)
}

// talksToParent reports whether the first process of the chain can be a program that the next
// one started to talk to: its standard input and output are both pipes that the next one does
// not have as its own. A program in a shell has the terminal, a file, or one of those of the
// shell.
func talksToParent(chain []contract.ProcessIdentity) (bool, error) {
	for fd := range 2 {
		end, err := stdio(int(chain[0].Pid), fd)
		if err != nil || end == "" {
			return false, err
		}
		if len(chain) == 1 {
			continue
		}
		parent, err := stdio(int(chain[1].Pid), fd)
		if err != nil || end == parent {
			return false, err
		}
	}
	return true, nil
}
