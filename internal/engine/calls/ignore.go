package calls

import (
	"context"
	"fmt"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/policy"
)

// ErrInvalidPolicy reports a stored policy that cannot be applied to a call.
var ErrInvalidPolicy = policy.ErrInvalid

// firstRule returns the first rule of the server in the run's policy whose match names the
// tool. It does not evaluate the rule's when. It returns nil when the run has no policy, or no
// rule names the tool.
func firstRule(ctx context.Context, tx *journal.Tx, run *journal.Run, server, tool string) (*policy.Rule, error) {
	if run.PolicyVersion == nil {
		return nil, nil
	}
	doc, err := policy.Version(ctx, tx, *run.PolicyVersion)
	if err != nil {
		return nil, err
	}
	rule, err := doc.Rule(server, tool)
	if err != nil {
		return nil, fmt.Errorf("policy version %d: %w", *run.PolicyVersion, err)
	}
	return rule, nil
}

// ignoredArgs returns the paths of the arguments that the run's policy leaves out of the
// argument hash of the call, so that volatile values such as request ids or times do not keep
// a call from matching its recorded one (design 2.4). The run keeps the policy version that was
// active when it was made: a later policy never makes a recorded call look new. A replay run
// keeps the version of its source run (#592), so its calls hash as the recorded ones; with
// another version a call misses the replay set, and a write waits on a gate.
//
// The paths are the ignore_args of the first rule under the server sdk whose match names the
// tool or step name. That rule's when is not checked: the key of a call cannot depend on the
// values that it leaves out. Only SDK tools and steps have them: a caller counts its calls by
// their key before it begins one, and the shim cannot know the policy of the run (#590), so an
// MCP call hashes all its arguments. So no MCP server, also one named sdk, gets these rules.
func ignoredArgs(ctx context.Context, tx *journal.Tx, run *journal.Run, c *Call) ([]policy.Path, error) {
	tool := c.Tool
	if c.Kind == journal.StepKindStep {
		tool = c.StepName
	}
	if c.Kind != journal.StepKindTool && c.Kind != journal.StepKindStep || tool == nil {
		return nil, nil
	}
	rule, err := firstRule(ctx, tx, run, policy.SDKServer, *tool)
	if rule == nil || err != nil {
		return nil, err
	}
	return rule.IgnoreArgs, nil
}

// idempotent reports whether the run's policy says that the call of the step is safe to send
// upstream again: the first rule whose match names its tool has idempotent: true (design 3.4).
// The MCP idempotentHint is not trusted, and a begin cannot say it: only a user's policy can. A
// rule with a when is not idempotent here: such a write waits on a gate.
func idempotent(ctx context.Context, tx *journal.Tx, run *journal.Run, st *journal.Step) (bool, error) {
	server, tool := policy.Names(st)
	if tool == "" {
		return false, nil
	}
	rule, err := firstRule(ctx, tx, run, server, tool)
	return rule != nil && rule.Idempotent && !rule.Conditional(), err
}
