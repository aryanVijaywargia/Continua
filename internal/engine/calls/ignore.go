package calls

import (
	"context"
	"errors"
	"fmt"
	"slices"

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
	doc, err := loadPolicy(ctx, tx, *run.PolicyVersion)
	if err != nil {
		return nil, err
	}
	rule, err := doc.Rule(server, tool)
	if err != nil {
		return nil, fmt.Errorf("policy version %d: %w", *run.PolicyVersion, err)
	}
	return rule, nil
}

// policyReader is the journal, or a transaction on it.
type policyReader interface {
	Policy(ctx context.Context, version int64) (journal.Policy, error)
}

func loadPolicy(ctx context.Context, reads policyReader, version int64) (*policy.Document, error) {
	stored, err := reads.Policy(ctx, version)
	if err != nil {
		return nil, err
	}
	doc, err := policy.Load(stored.Doc)
	if err != nil {
		return nil, fmt.Errorf("policy version %d: %w", version, err)
	}
	return doc, nil
}

// policyNames returns the server and the tool of the policy whose rules are for the step. The
// rules of an MCP tool are those of its server, and those of an SDK tool or step are under the
// server sdk. tool is "" for a step that no rule is for: a model call, a compensation, and a
// tool of an MCP server that is named sdk.
func policyNames(st *journal.Step) (server, tool string) {
	name := st.Tool
	server = policy.SDKServer
	switch st.Kind {
	case journal.StepKindMCP:
		if st.Server == nil || *st.Server == policy.SDKServer {
			return "", ""
		}
		server = *st.Server
	case journal.StepKindStep:
		name = st.StepName
	case journal.StepKindTool:
	case journal.StepKindModel, journal.StepKindUndo:
		return "", ""
	}
	if name == nil {
		return "", ""
	}
	return server, *name
}

// ErrIgnoreArgs reports a call whose run leaves arguments out of its key, while its caller counts and
// holds its calls by all of them (Call.IgnoreArgs). Such a caller would not hold back a call that the
// server takes for an earlier one whose end is still on its way, and the write would run twice.
var ErrIgnoreArgs = errors.New("the policy of the run ignores arguments of this call (ignore_args), and its caller compares " +
	"calls by all their arguments. An older `continua mcp wrap` does that: start the agent again with this version. So does an " +
	"SDK program that calls an MCP tool: use a run of its own for it")

// ignoredArgs returns the paths of the arguments that a run with this keying leaves out of the
// argument hash of the call, so that volatile values such as request ids or times do not keep
// a call from matching its recorded one (design 2.4). The run keeps the policy version that was
// active when it was made: a later policy never makes a recorded call look new. A replay run
// keeps the keying of its source run (#592), so its calls hash as the recorded ones.
//
// The paths are the ignore_args of the first rule whose match names the tool or step name, of
// the MCP server or of the server sdk (policyNames). That rule's when is not checked: the key of a
// call cannot depend on the values that it leaves out.
//
// A caller counts its calls by their key, and holds back an equal one until the server knows how
// the first one ended. So it has to know the paths before the server answers a begin (#753): begin
// answers one that was keyed by others with the right ones, and does nothing else. A run whose first
// MCP call came from a caller that cannot do this keys no MCP call without arguments
// (journal.Run.MCPIgnoreArgs).
func ignoredArgs(ctx context.Context, tx *journal.Tx, keying journal.Keying, c *Call) ([]policy.Path, error) {
	server, tool := policyNames(&journal.Step{Kind: c.Kind, Server: c.Server, Tool: c.Tool, StepName: c.StepName})
	if tool == "" || keying.PolicyVersion == 0 || c.Kind == journal.StepKindMCP && !keying.MCP {
		return nil, nil
	}
	rule, err := firstRule(ctx, tx, &journal.Run{PolicyVersion: &keying.PolicyVersion}, server, tool)
	if rule == nil || err != nil {
		return nil, err
	}
	return rule.IgnoreArgs, nil
}

// decideKeying gives the run of the first MCP call its keying (journal.Run.MCPIgnoreArgs).
func (c *newCall) decideKeying(ctx context.Context, tx *journal.Tx, run *journal.Run) error {
	if c.Kind != journal.StepKindMCP || run.MCPIgnoreArgs != nil {
		return nil
	}
	knows := c.IgnoreArgs != nil
	run.MCPIgnoreArgs = &knows
	updated, err := tx.UpdateRun(ctx, run)
	*run = updated
	return err
}

// ignoredIn returns the paths that the run leaves out of the key of the call, as text, and whether
// its caller keyed it by the same ones.
func (c *newCall) ignoredIn(ctx context.Context, tx *journal.Tx, run *journal.Run) (paths []string, same bool, err error) {
	ignored, err := ignoredArgs(ctx, tx, run.Keying(), c.Call)
	if err != nil {
		return nil, false, err
	}
	paths = make([]string, len(ignored))
	for i, path := range ignored {
		paths[i] = path.String()
	}
	if c.IgnoreArgs == nil {
		if c.Kind == journal.StepKindMCP && len(paths) > 0 {
			return nil, false, ErrIgnoreArgs
		}
		return nil, true, nil
	}
	return paths, slices.Equal(paths, c.IgnoreArgs), nil
}

// hashIn returns the argument hash of the call in a run with this keying, and whether it leaves
// arguments out. The hash of a recorded call can be compared only with one that left out the same.
func (c *newCall) hashIn(ctx context.Context, tx *journal.Tx, keying journal.Keying) (argsHash string, ignores bool, err error) {
	ignored, err := ignoredArgs(ctx, tx, keying, c.Call)
	if err != nil || len(ignored) == 0 {
		return c.fullHash, false, err
	}
	argsHash, err = hashArgs(c.input.Value(), ignored)
	return argsHash, true, err
}

// hashInOther is hashIn for another run than that of the call. found is false when the policy of that
// run cannot be read for the call: then no equal call ran there.
func (c *newCall) hashInOther(ctx context.Context, tx *journal.Tx, keying journal.Keying) (argsHash string, found bool, err error) {
	argsHash, _, err = c.hashIn(ctx, tx, keying)
	if errors.Is(err, ErrInvalidPolicy) {
		return "", false, nil
	}
	return argsHash, err == nil, err
}

// idempotent reports whether the run's policy says that the call of the step is safe to send
// upstream again: the first rule whose match names its tool has idempotent: true (design 3.4).
// The MCP idempotentHint is not trusted, and a begin cannot say it: only a user's policy can. A
// rule with a when is not idempotent here: such a write waits on a gate.
func idempotent(ctx context.Context, tx *journal.Tx, run *journal.Run, st *journal.Step) (bool, error) {
	server, tool := policyNames(st)
	if tool == "" {
		return false, nil
	}
	rule, err := firstRule(ctx, tx, run, server, tool)
	return rule != nil && rule.Idempotent && !rule.Conditional(), err
}
