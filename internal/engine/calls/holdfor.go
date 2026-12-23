package calls

import (
	"context"
	"time"

	"github.com/continua-ai/continua/internal/engine/journal"
)

// defaultHoldFor is how long a shim holds the call of an agent that nobody measured. The MCP
// clients that stop a call by themselves do it after 60 s or more, and an agent that stops first
// hears nothing of the gate.
const defaultHoldFor = 50 * time.Second

// holdByClient has how long a shim holds a call for an MCP client, by its clientInfo.name. Add
// only a value that somebody measured with the client, and write down its version: a value that is
// too long loses the answer of each held call. Nobody measured one yet.
var holdByClient = map[string]time.Duration{}

// holdFor returns how long the caller holds the call for a decision on its gate: as the policy of
// the run says (hold_for), else as the client of the agent takes it (holdByClient), else
// defaultHoldFor.
func holdFor(ctx context.Context, tx *journal.Tx, c *newCall) (time.Duration, error) {
	if c.ruling.HoldFor > 0 {
		return c.ruling.HoldFor, nil
	}
	executor, err := tx.Executor(ctx, c.ExecutorID)
	if err != nil {
		return 0, err
	}
	if executor.ClientInfo != nil {
		if measured, ok := holdByClient[executor.ClientInfo.Name]; ok {
			return measured, nil
		}
	}
	return defaultHoldFor, nil
}
