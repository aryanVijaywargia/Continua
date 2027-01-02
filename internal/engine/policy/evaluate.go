package policy

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// Call is what the policy looks at in a call.
type Call struct {
	Server string
	Tool   string
	Args   json.RawMessage
	// ReadOnlyHint is the MCP annotation of the tool. It counts only for a server with
	// trust_annotations. For the server sdk it says that the program declared the tool as a read,
	// and always counts: that is the user's own code.
	ReadOnlyHint bool
}

// Decision is what the policy says about a call.
type Decision struct {
	Verdict Verdict
	Effect  journal.StepEffect
	// GateTimeout and OnTimeout are for the gate of VerdictRequireApproval. They are zero with
	// another verdict, which waits for nobody.
	GateTimeout time.Duration
	OnTimeout   journal.GateTimeoutAction
	// HoldFor is how long the agent's call waits for a decision on its gate, of any kind, before
	// the agent hears that it has to make the call again. It is zero when the document does not
	// say it.
	HoldFor time.Duration
	// Rule is the rule that decided, or nil when a default did.
	Rule *Rule
	// Ambiguous is true when another rule that asks for an approval can be for the call too: its when
	// cannot be evaluated. An approval of other arguments under Rule says nothing about that one.
	Ambiguous bool
}

// Evaluate returns the decision of the document about the call. Rules are tried in order, and
// the first one that applies wins. When a when cannot be evaluated, the call gets the strictest
// of the decisions of such rules and the one that it gets without them.
func (d *Document) Evaluate(c *Call) (Decision, error) {
	args, err := decode(c.Args)
	if err != nil {
		return Decision{}, fmt.Errorf("decode the arguments: %w", err)
	}
	defaults := d.defaults.over(builtIn)
	s := d.server(c.Server)
	effect := journal.StepEffectWrite
	if c.ReadOnlyHint && (c.Server == SDKServer || s != nil && s.trusted) {
		effect = journal.StepEffectRead
	}
	if s == nil {
		return decide(nil, defaults, effect), nil
	}
	if s.err != nil {
		return Decision{}, s.err
	}
	defaults = s.defaults.over(defaults)
	certain := decide(nil, defaults, effect)
	// The tool can read another value of a repeated key than the policy (decodeOnce).
	repeatsKey := RepeatsKey(c.Args, args)
	var possible []Decision
rules:
	for _, rule := range s.rules {
		named, err := rule.names(c.Tool)
		if err != nil {
			return Decision{}, err
		}
		if !named {
			continue
		}
		applies := yes
		switch {
		case rule.when == nil:
		case repeatsKey:
			applies = unknown
		default:
			applies = rule.when.holds(args)
		}
		switch applies {
		case yes:
			certain = decide(rule, defaults, effect)
			break rules
		case unknown:
			possible = append(possible, decide(rule, defaults, effect))
		}
	}
	return strictest(&certain, possible), nil
}

// decide returns the decision of the rule, or of the defaults without one. effect is that of
// the tool when the rule does not say it.
func decide(rule *Rule, defaults settings, effect journal.StepEffect) Decision {
	if rule != nil {
		defaults = rule.over(defaults)
		if rule.effect != "" {
			effect = rule.effect
		}
	}
	decision := Decision{Verdict: defaults.verdict, Effect: effect, HoldFor: defaults.holdFor, Rule: rule}
	if decision.Verdict == VerdictRequireApproval {
		decision.GateTimeout, decision.OnTimeout = defaults.gateTimeout, defaults.onTimeout
	}
	return decision
}

// strictness orders the verdicts.
var strictness = map[Verdict]int{VerdictAllow: 0, VerdictRequireApproval: 1, VerdictDeny: 2}

// strictest returns the decision that allows no more than certain and than each possible one:
// the strictest verdict with its rule, and a write when one of them is a write. A possible rule
// is the rule of the result only when its verdict is stricter than those before it.
//
// The wait combines the decisions that wait, all of them together. When some of them deny after
// their wait, the result does too, after the shortest wait of these: the others do not stop an
// approval that comes later. When all of them allow, the call would run after the wait without
// an approval, so the longest wait is the strictest. How long an agent waits allows nothing, so
// HoldFor is the one of certain.
func strictest(certain *Decision, possible []Decision) Decision {
	result := *certain
	for i := range possible {
		if strictness[possible[i].Verdict] > strictness[result.Verdict] {
			result.Verdict, result.Rule = possible[i].Verdict, possible[i].Rule
		}
		if possible[i].Effect == journal.StepEffectWrite {
			result.Effect = journal.StepEffectWrite
		}
	}
	result.GateTimeout, result.OnTimeout = 0, ""
	if result.Verdict != VerdictRequireApproval {
		return result
	}
	waits := map[journal.GateTimeoutAction][]time.Duration{}
	for _, d := range append(possible, *certain) {
		if d.Verdict == VerdictRequireApproval {
			waits[d.OnTimeout] = append(waits[d.OnTimeout], d.GateTimeout)
			result.Ambiguous = result.Ambiguous || d.Rule != result.Rule
		}
	}
	if denies := waits[journal.GateTimeoutDeny]; len(denies) > 0 {
		result.GateTimeout, result.OnTimeout = slices.Min(denies), journal.GateTimeoutDeny
	} else {
		result.GateTimeout, result.OnTimeout = slices.Max(waits[journal.GateTimeoutAllow]), journal.GateTimeoutAllow
	}
	return result
}
