package policy

import (
	"encoding/json"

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
		list = append(list, Warning{
			WarningInvalid, "This part cannot be read, and the calls that need it fail: " + problem.Message + ".", problem.Place,
		})
	}
	list = append(list, notEnforced("defaults", d.defaults.verdict)...)
	for _, s := range d.servers {
		list = append(list, notEnforced(inside(s.place, "default"), s.defaults.verdict)...)
		for _, rule := range s.rules {
			if rule.err == nil {
				list = append(list, s.lint(rule, d.defaults.over(builtIn))...)
			}
		}
	}
	return list
}

// lint returns the warnings about a rule of the server.
func (s *server) lint(r *Rule, defaults settings) []Warning {
	list := notEnforced(r.Place, r.verdict)
	if len(r.IgnoreArgs) > 0 && s.name != SDKServer {
		list = append(list, Warning{
			WarningNoEffect, "Only the rules of the server sdk use ignore_args. A call of an MCP tool is matched by all its arguments.",
			inside(r.Place, "ignore_args"),
		})
	}
	if r.Idempotent && r.when != nil {
		list = append(list, Warning{
			WarningNoEffect, "idempotent does nothing in a rule with a when. A call that may have run still waits on a gate.",
			inside(r.Place, "idempotent"),
		})
	}
	// In a trusted server, the hint of each tool says whether it is a write.
	isWrite := r.effect == journal.StepEffectWrite || r.effect == "" && !s.trusted
	if !isWrite || r.over(s.defaults.over(defaults)).verdict != VerdictAllow {
		return list
	}
	switch string(r.Undo) {
	case "":
		list = append(list, Warning{
			WarningWriteWithoutUndo, "The rule allows this write without an approval, and it has no undo.", r.Place,
		})
	case undoIrreversible:
		list = append(list, Warning{
			WarningIrreversibleAllowed, "Nothing can undo this write, and the rule allows it without an approval.", r.Place,
		})
	}
	return list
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
