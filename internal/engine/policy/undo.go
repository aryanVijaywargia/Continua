package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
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
	// IsError is true when the caller says that the tool reported an error. The isError of an MCP
	// tool result says it too.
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
//   - JSON does not say which value went upstream or came back: a key is twice in one object, or
//     the value has a character that is not valid Unicode;
//   - the tool reported an error, so the write may not have happened, or only a part of it;
//   - the when of a rule cannot be evaluated, and the rule has another undo than the next one;
//   - the rule or its undo cannot be read (Load).
//
// A rule that says that the tool is a read has no undo.
func (d *Document) Undo(w *Write) Undo {
	args := sync.OnceValues(func() (any, error) { return decodeOnce(w.Args, "the arguments of the call") })
	result := sync.OnceValues(func() (any, error) { return decodeOnce(w.Result, "the result of the call") })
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
	if declared.tool != "" && spec.Server == "" {
		spec.Server = w.Server
	}
	switch {
	case rule.undoErr != nil:
		return ByHand(&journal.UndoSpec{PolicyRule: rule.Place}, fmt.Sprintf("Continua cannot read the undo of the policy rule: %v.", rule.undoErr))
	case declared.manual == "" && declared.tool == "":
		return Undo{State: journal.UndoStateIrreversible, Spec: spec}
	}
	switch failed, err := w.failed(result); {
	case failed:
		return ByHand(spec, "The tool reported an error, so Continua does not know whether the call changed something.")
	case declared.manual != "":
		return Undo{State: journal.UndoStateManual, Spec: spec}
	case err != nil:
		return ByHand(spec, fmt.Sprintf("Continua does not know for sure what the result says, because %v.", err))
	}
	f := &filler{args: args, result: result}
	if w.MCP {
		f.result = sync.OnceValues(func() (any, error) { return toolValue(result()) })
	}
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
				return nil, fmt.Sprintf("Continua cannot tell which policy rule is for this call, because %v.", err)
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

// decodeOnce is decode for a value that must have each key once in an object: programs do not
// agree on which value of a repeated key counts. It returns the value also with this error, which
// calls the value name.
func decodeOnce(text json.RawMessage, name string) (any, error) {
	v, err := decode(text)
	if err == nil && RepeatsKey(text, v) {
		err = fmt.Errorf("an object in %s has a key twice", name)
	}
	return v, err
}

// RepeatsKey reports whether an object in the JSON text has a key twice. decoded is its value.
func RepeatsKey(text json.RawMessage, decoded any) bool {
	return countKeys(decoded) != countColons(text)
}

// countKeys returns the number of keys in all objects of a decoded value.
func countKeys(v any) (n int) {
	switch v := v.(type) {
	case map[string]any:
		n = len(v)
		for _, item := range v {
			n += countKeys(item)
		}
	case []any:
		for _, item := range v {
			n += countKeys(item)
		}
	}
	return n
}

// countColons returns the number of colons outside of the texts of the JSON: one for each key.
func countColons(text json.RawMessage) (n int) {
	inString := false
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case inString && c == '\\':
			i++ // the escaped character can be a quote
		case c == '"':
			inString = !inString
		case !inString && c == ':':
			n++
		}
	}
	return n
}

// failed reports whether the tool reported an error. It fails for an MCP tool result that does
// not say it for sure, such as one that has isError twice.
func (w *Write) failed(result func() (any, error)) (bool, error) {
	if w.IsError || !w.MCP {
		return w.IsError, nil
	}
	value, err := result()
	if err != nil {
		return false, err
	}
	fields, _ := value.(map[string]any)
	switch isError := fields["isError"].(type) {
	case nil:
		return false, nil
	case bool:
		return isError, nil
	}
	return false, errors.New("its isError is not true or false")
}

// toolValue returns the value that the references to the result of an MCP tool read.
func toolValue(value any, err error) (any, error) {
	if err != nil {
		return nil, err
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
			return decodeOnce(json.RawMessage(text), "the text of the result of the call")
		}
		return nil, errors.New("the text of the result of the call is not JSON")
	}
	return nil, errors.New("the result of the call has no JSON")
}
