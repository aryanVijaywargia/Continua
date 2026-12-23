package policy

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/engine/journal"
)

// Warning is something in a document that can surprise its user, and does not stop the store.
type Warning struct {
	Code    string
	Message string
	// Place is where it is in the document.
	Place string
}

// The codes of the warnings.
const (
	// WarningVerdictNotEnforced is for each verdict that is not allow, until #595.
	WarningVerdictNotEnforced = "verdict_not_enforced"
	// WarningNoEffect is for a field that does nothing where it is.
	WarningNoEffect = "no_effect"
	// WarningIdempotentPattern is for idempotent on a pattern with a *.
	WarningIdempotentPattern = "idempotent_pattern"
	// WarningWriteWithoutUndo is for a write that runs with no approval and has no undo.
	WarningWriteWithoutUndo = "write_without_undo"
	// WarningIrreversibleAllowed is for a tool that runs with no approval and cannot be undone.
	WarningIrreversibleAllowed = "irreversible_allowed"
	// WarningInvalid is for each problem of a stored document.
	WarningInvalid = "invalid_policy"
)

// Warnings returns the warnings about the document of a stored version. A document that Parse
// would refuse has one for each problem.
func Warnings(raw json.RawMessage) []Warning {
	d, p := parse(raw, true)
	var list []Warning
	for _, problem := range *p.all {
		effect := "the calls that need it fail"
		if d.inUndo(problem) {
			effect = "the calls that need it have to be undone by hand"
		}
		list = append(list, Warning{
			WarningInvalid, "This part cannot be read, and " + effect + ": " + problem.Message + ".", problem.Place,
		})
	}
	list = append(list, notEnforced("defaults", d.defaults.verdict)...)
	list = append(list, d.lintHoldFor()...)
	comparisons := maxShadowComparisons
	for _, s := range d.servers {
		list = append(list, notEnforced(inside(s.place, "default"), s.defaults.verdict)...)
		for i, rule := range s.rules {
			if rule.err != nil {
				continue
			}
			list = append(list, notEnforced(rule.Place, rule.verdict)...)
			if rule.Idempotent || len(rule.IgnoreArgs) > 0 {
				list = append(list, s.lintFirstRuleFields(rule, shadowed(rule, s.rules[:i], &comparisons))...)
			}
			list = append(list, s.lintUndo(rule, d.defaults.over(builtIn))...)
		}
	}
	return list
}

// lintHoldFor returns the warnings about each hold_for for SDK programs.
func (d *Document) lintHoldFor() []Warning {
	s := d.server(SDKServer)
	if s == nil {
		return nil
	}
	var list []Warning
	warn := func(place string, says settings) {
		if says.holdFor != 0 {
			list = append(list, Warning{
				WarningNoEffect, "hold_for does nothing for an SDK program: its call waits until somebody decides.",
				inside(place, "hold_for"),
			})
		}
	}
	warn(inside(s.place, "default"), s.defaults)
	for _, rule := range s.rules {
		warn(rule.Place, rule.settings)
	}
	return list
}

// inUndo reports whether the problem is one of the undo of a rule.
func (d *Document) inUndo(problem Problem) bool {
	for _, s := range d.servers {
		for _, rule := range s.rules {
			var invalid *InvalidError
			if errors.As(rule.undoErr, &invalid) && slices.Contains(invalid.Problems, problem) {
				return true
			}
		}
	}
	return false
}

// maxShadowComparisons bounds the search for rules that never apply in one document. After it,
// such a rule has no warning.
const maxShadowComparisons = 1_000_000

// shadowed reports whether earlier rules name all the tools of the rule: for each of its
// patterns, one earlier pattern matches all that it matches. That is so when the earlier one
// matches the text of the pattern, because only a * matches a *.
func shadowed(r *Rule, earlier []*Rule, comparisons *int) bool {
	return !slices.ContainsFunc(r.match, func(pattern string) bool {
		for _, e := range earlier {
			if *comparisons -= len(e.match); *comparisons < 0 {
				return true
			}
			if e.match.matches(pattern) {
				return false
			}
		}
		return true
	})
}

// lintFirstRuleFields returns the warnings about idempotent and ignore_args, which come from the
// first rule that names a tool, with any when.
func (s *server) lintFirstRuleFields(r *Rule, shadowed bool) []Warning {
	const never = " does nothing here: it comes only from the first rule that names a tool, and earlier rules name all the tools of this one."
	var list []Warning
	warn := func(code, field, message string) {
		list = append(list, Warning{code, message, inside(r.Place, field)})
	}
	if len(r.IgnoreArgs) > 0 {
		if s.name != SDKServer {
			warn(WarningNoEffect, "ignore_args", "Only the rules of the server sdk use ignore_args. A call of an MCP tool is matched by all its arguments.")
		} else if shadowed {
			warn(WarningNoEffect, "ignore_args", "ignore_args"+never)
		}
	}
	hasStar := slices.ContainsFunc(r.match, func(pattern string) bool { return strings.Contains(pattern, "*") })
	switch {
	case !r.Idempotent:
	case shadowed:
		warn(WarningNoEffect, "idempotent", "idempotent"+never)
	case r.when != nil:
		warn(WarningNoEffect, "idempotent", "idempotent does nothing in a rule with a when. A call that may have run still waits on a gate.")
	case hasStar && r.effect != journal.StepEffectRead:
		warn(WarningIdempotentPattern, "idempotent", "This works now, for each tool that the pattern names: a call that may have run is sent again "+
			"without a gate, so a write can happen twice. Name only tools that are safe to send again.")
	}
	return list
}

// lintUndo returns the warnings about an undo of a read, and about a write that runs without an
// approval.
func (s *server) lintUndo(r *Rule, defaults settings) []Warning {
	if r.effect == journal.StepEffectRead && r.Undo != nil {
		return []Warning{{WarningNoEffect, "undo does nothing here: the rule says that the tool is a read.", inside(r.Place, "undo")}}
	}
	// In a trusted server, the hint of each tool says whether it is a write. A tool that is
	// irreversible is one.
	isWrite := r.effect == journal.StepEffectWrite || r.effect == "" && (!s.trusted || string(r.Undo) == undoIrreversible)
	if !isWrite || r.over(s.defaults.over(defaults)).verdict != VerdictAllow {
		return nil
	}
	switch string(r.Undo) {
	case "":
		return []Warning{{WarningWriteWithoutUndo, "The rule allows this write without an approval, and it has no undo.", r.Place}}
	case undoIrreversible:
		return []Warning{{WarningIrreversibleAllowed, "Nothing can undo this write, and the rule allows it without an approval.", r.Place}}
	}
	return nil
}

func notEnforced(place string, verdict Verdict) []Warning {
	if verdict == "" || verdict == VerdictAllow {
		return nil
	}
	return []Warning{{
		WarningVerdictNotEnforced, "Continua stores the verdict " + string(verdict) + " but does not enforce it yet: " +
			"these calls still run, without an approval.", inside(place, "verdict"),
	}}
}
