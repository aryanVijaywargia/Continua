package calls

import (
	"context"
	"log/slog"
	"time"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/policy"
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
// defaultHoldFor. A policy that cannot be read changes nothing here: the call waits, and does not
// run.
func holdFor(ctx context.Context, tx *journal.Tx, run *journal.Run, c *newCall) (time.Duration, error) {
	says, err := policyHoldFor(ctx, tx, run, c)
	if err != nil {
		slog.WarnContext(ctx, "engine_hold_for_unknown", "run_id", run.ID, "error", err)
	}
	if says > 0 {
		return says, nil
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

// policyHoldFor returns the hold_for of the run's policy for the call, or 0 without one.
func policyHoldFor(ctx context.Context, tx *journal.Tx, run *journal.Run, c *newCall) (time.Duration, error) {
	server, tool := policyNames(&journal.Step{Kind: c.Kind, Server: c.Server, Tool: c.Tool, StepName: c.StepName})
	if run.PolicyVersion == nil || tool == "" {
		return 0, nil
	}
	doc, err := loadPolicy(ctx, tx, *run.PolicyVersion)
	if err != nil {
		return 0, err
	}
	decision, err := doc.Evaluate(&policy.Call{Server: server, Tool: tool, Args: c.input.Value()})
	return decision.HoldFor, err
}
