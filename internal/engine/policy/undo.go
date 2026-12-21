package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/continua-ai/continua/internal/engine/journal"
)

// undoDeclaration is the undo of a rule: a compensator call, or a text for a user, or neither
// for a tool that nothing can undo.
type undoDeclaration struct {
	manual string
	tool   string
	// server is "" for the server of the rule.
	server     string
	idempotent bool
	// args is a decoded JSON object with a template in place of each text that has one.
	args any
}

// Write is a write that completed, as far as its undo depends on it.
type Write struct {
	Server string
	Tool   string
	// Args are the arguments that went upstream.
	Args   json.RawMessage
	Result json.RawMessage
	// MCP is true for a Result that is an MCP tool result. Its value is then its
	// structuredContent, or else its first text as JSON. Another result is the value itself.
	MCP bool
	// IsError is true when the tool reported an error.
	IsError bool
}

// Undo is what the policy says about the undo of a completed write.
type Undo struct {
	// State is none, available, manual or irreversible.
	State journal.UndoState
	// Spec is nil for the state none. Its Args and PolicyVersion are not set.
	Spec *journal.UndoSpec
	// Args are the filled arguments of the compensator, for the state available.
	Args json.RawMessage
}

// Undo returns the undo of a completed write: that of the rule that Evaluate finds for its
// arguments, with the templates filled. It does not fail. When it cannot be sure what undoes the
// write, a user has to undo it by hand, and the spec has the reason: an undo of the wrong thing
// is worse than none. That is so when
//
//   - a template has no value, or an empty one;
//   - the tool reported an error, so the write may not have happened, or only a part of it;
//   - the when of a rule cannot be evaluated, and the rule has another undo than the next one;
//   - the rule or its undo cannot be read (Load).
//
// A rule that says that the tool is a read has no undo.
func (d *Document) Undo(w *Write) Undo {
	args := sync.OnceValues(func() (any, error) { return decode(w.Args) })
	rule, problem := d.undoRule(w, args)
	if problem != "" {
		return ByHand(&journal.UndoSpec{}, problem)
	}
	if rule == nil {
		return Undo{State: journal.UndoStateNone}
	}
	declared := rule.undo
	spec := &journal.UndoSpec{
		Server: declared.server, Tool: declared.tool, Idempotent: declared.idempotent,
		Instruction: declared.manual, PolicyRule: rule.Place,
	}
	const toolFailed = "The tool reported an error, so Continua does not know whether the call changed something."
	switch {
	case rule.undoErr != nil:
		return ByHand(&journal.UndoSpec{PolicyRule: rule.Place}, fmt.Sprintf("Continua cannot read the undo of the policy rule: %v.", rule.undoErr))
	case declared.manual != "" && w.IsError:
		return ByHand(spec, toolFailed)
	case declared.manual != "":
		return Undo{State: journal.UndoStateManual, Spec: spec}
	case declared.tool == "":
		return Undo{State: journal.UndoStateIrreversible, Spec: spec}
	}
	if spec.Server == "" {
		spec.Server = w.Server
	}
	if w.IsError {
		return ByHand(spec, toolFailed)
	}
	f := &filler{args: args, result: sync.OnceValues(w.result)}
	if err := f.write(declared.args); err != nil {
		return ByHand(spec, fmt.Sprintf("Continua could not fill the arguments of %s: %v.", declared.tool, err))
	}
	return Undo{State: journal.UndoStateAvailable, Spec: spec, Args: f.out.Bytes()}
}

// ByHand returns the undo of a write that a user has to undo, for this reason. The spec keeps
// what is known.
func ByHand(spec *journal.UndoSpec, reason string) Undo {
	spec.Reason = reason + " Look at the arguments and the result of the call, and undo it by hand if it is necessary."
	return Undo{State: journal.UndoStateManual, Spec: spec}
}

// undoRule returns the rule with the undo of the write, or nil when it has none. The rule is
// also nil when nobody can tell which one it is, for the reason problem, a text for a user.
func (d *Document) undoRule(w *Write, args func() (any, error)) (rule *Rule, problem string) {
	s := d.server(w.Server)
	if s == nil {
		return nil, ""
	}
	if s.err != nil {
		return nil, fmt.Sprintf("Continua cannot read the policy of the server %s: %v.", w.Server, s.err)
	}
	// possible are the rules that can be the one that applies, and last nil when it can be none.
	possible := []*Rule{nil}
rules:
	for _, rule := range s.rules {
		named, err := rule.names(w.Tool)
		if err != nil {
			return nil, fmt.Sprintf("Continua cannot read a policy rule that can be for this call: %v.", err)
		}
		if !named {
			continue
		}
		applies := yes
		if rule.when != nil {
			decoded, err := args()
			if err != nil {
				return nil, fmt.Sprintf("Continua cannot read the arguments of the call: %v.", err)
			}
			applies = rule.when.holds(decoded)
		}
		switch applies {
		case yes:
			possible[len(possible)-1] = rule
			break rules
		case unknown:
			possible = slices.Insert(possible, len(possible)-1, rule)
		}
	}
	for _, other := range possible[1:] {
		if !sameUndo(possible[0], other) {
			return nil, fmt.Sprintf("Continua cannot tell whether the policy rule %s is for this call, because its when "+
				"cannot be evaluated for the arguments. Without that rule, the policy says something else about the undo.", possible[0].Place)
		}
	}
	if possible[0].hasUndo() {
		return possible[0], ""
	}
	return nil, ""
}

// hasUndo reports whether the rule, which can be nil, has an undo. A read has nothing to undo.
func (r *Rule) hasUndo() bool { return r != nil && r.Undo != nil && r.effect != journal.StepEffectRead }

// sameUndo reports whether two rules have the same undo, or both none.
func sameUndo(a, b *Rule) bool {
	if !a.hasUndo() || !b.hasUndo() {
		return a.hasUndo() == b.hasUndo()
	}
	return sameJSON(a.Undo, b.Undo)
}

// result returns the value that the references to the result read.
func (w *Write) result() (any, error) {
	value, err := decode(w.Result)
	if err != nil || !w.MCP {
		return value, err
	}
	result, _ := value.(map[string]any)
	if structured := result["structuredContent"]; structured != nil {
		return structured, nil
	}
	content, _ := result["content"].([]any)
	for _, item := range content {
		block, _ := item.(map[string]any)
		if block["type"] != "text" {
			continue
		}
		if text, _ := block["text"].(string); json.Valid([]byte(text)) {
			return decode(json.RawMessage(text))
		}
		return nil, errors.New("the text of the result of the call is not JSON")
	}
	return nil, errors.New("the result of the call has no JSON")
}
