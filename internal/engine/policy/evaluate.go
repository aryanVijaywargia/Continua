package policy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"github.com/continua-ai/continua/internal/engine/journal"
)

// Call is what the policy looks at in a call.
type Call struct {
	Server string
	Tool   string
	Args   json.RawMessage
	// ReadOnlyHint is the MCP annotation of the tool. It counts only for a server with
	// trust_annotations.
	ReadOnlyHint bool
}

// Decision is what the policy says about a call.
type Decision struct {
	Verdict Verdict
	Effect  journal.StepEffect
	// GateTimeout and OnTimeout are for the gate of VerdictRequireApproval.
	GateTimeout time.Duration
	OnTimeout   journal.GateTimeoutAction
	// Rule is the rule that decided, or nil when a default did.
	Rule *Rule
}

// Evaluate returns the decision of the document about the call. Rules are tried in order, and
// the first one that applies wins. When a when cannot be evaluated, the call gets the stricter
// of the decision of that rule and the one that it gets without the rule.
func (d *Document) Evaluate(c *Call) (Decision, error) {
	decoder := json.NewDecoder(bytes.NewReader(c.Args))
	decoder.UseNumber()
	var args any
	if err := decoder.Decode(&args); err != nil {
		return Decision{}, fmt.Errorf("decode the arguments: %w", err)
	}
	defaults := d.defaults.over(builtIn)
	s := d.server(c.Server)
	if s == nil {
		return decide(nil, defaults, journal.StepEffectWrite), nil
	}
	if s.err != nil {
		return Decision{}, s.err
	}
	defaults = s.defaults.over(defaults)
	effect := journal.StepEffectWrite
	if s.trusted && c.ReadOnlyHint {
		effect = journal.StepEffectRead
	}

	decision := decide(nil, defaults, effect)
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
		if rule.when != nil {
			applies = rule.when.holds(args)
		}
		switch applies {
		case yes:
			decision = decide(rule, defaults, effect)
			break rules
		case unknown:
			possible = append(possible, decide(rule, defaults, effect))
		}
	}
	for i := range possible {
		decision = decision.stricter(&possible[i])
	}
	return decision, nil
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
	return Decision{
		Verdict: defaults.verdict, Effect: effect, GateTimeout: defaults.gateTimeout, OnTimeout: defaults.onTimeout, Rule: rule,
	}
}

// strictness orders the verdicts.
var strictness = map[Verdict]int{VerdictAllow: 0, VerdictRequireApproval: 1, VerdictDeny: 2}

// stricter returns d with each field of other that protects more: the verdict with its rule, a
// write, a shorter wait, and a deny after the wait. So a rule that may not apply is the rule of
// the result only when its verdict is stricter.
func (d Decision) stricter(other *Decision) Decision {
	if strictness[other.Verdict] > strictness[d.Verdict] {
		d.Verdict, d.Rule = other.Verdict, other.Rule
	}
	if other.Effect == journal.StepEffectWrite {
		d.Effect = other.Effect
	}
	if other.OnTimeout == journal.GateTimeoutDeny {
		d.OnTimeout = other.OnTimeout
	}
	d.GateTimeout = min(d.GateTimeout, other.GateTimeout)
	return d
}
