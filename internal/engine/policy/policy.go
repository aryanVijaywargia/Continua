// Package policy is the policy document of engine v2 (#594): it parses and checks a document,
// finds the rule and the verdict of a call, and stores the versions.
//
// A document has defaults and, for each server, a default and an ordered list of rules for its
// tools. The rules of SDK tools and steps are under the server "sdk". For a call, the first rule
// of its server whose match names the tool and whose when holds wins. What the rule does not say
// comes from the default of the server, then from defaults, then from the built-in default:
// allow, write, 24h, deny. hold_for has no built-in default here: the server then chooses by the
// client of the agent (internal/engine/calls).
//
// internal/engine/calls applies the document: a begin gets the verdict, the effect, the timeouts and
// the hold_for of its call (#595, #589), and the rules of the server sdk have ignore_args. An undo is
// filled and stored when a write completes (Undo), and nothing runs it yet (#602).
//
// # What cannot be evaluated
//
// A comparison with a value that the arguments do not have, or that has another type than the
// value of the rule, is neither true nor false. Then it is not known whether the rule applies,
// and the call gets the strictest of the results with and without it (strictest). So a
// call never escapes a rule that asks for an approval, and never gets a rule that allows more,
// because an argument is missing or has another type. In all, a false comparison decides, and
// in any, a true one: a missing value beside it changes nothing.
//
// No when can be evaluated for arguments that have a key twice in one object: programs do not agree
// on which of the two values counts, so the tool can read another one than the policy.
//
// # Strict and stored documents
//
// Parse is strict: each unknown field, operator or value is a Problem that says where it is.
// Load reads a stored version, which can come from another continua. It fails for a document
// that it cannot read. A problem in one server fails the calls of this server, and a problem in
// one rule the calls that the rule names. A call never skips a rule that it cannot read. A
// problem in an undo fails no call: a user then has to undo the write by hand.
package policy

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/engine/journal"
)

// SDKServer is the server of the document under which the rules of SDK tools and steps are.
const SDKServer = "sdk"

// DefaultGateTimeout is how long a gate waits when the document does not say it.
const DefaultGateTimeout = 24 * time.Hour

// Verdict is what the policy says about a call.
type Verdict string

// The verdicts of a call.
const (
	VerdictAllow           Verdict = "allow"
	VerdictDeny            Verdict = "deny"
	VerdictRequireApproval Verdict = "require_approval"
)

// ErrInvalid reports a policy document that cannot be read, or a part of one that cannot be
// applied to a call.
var ErrInvalid = errors.New("invalid policy")

// Problem is one mistake in a document.
type Problem struct {
	// Place is where it is, such as servers.github.tools[0].when.op. "" is the document itself.
	Place   string
	Message string
}

// InvalidError has the problems of a document or of a part of it. It is an ErrInvalid.
type InvalidError struct{ Problems []Problem }

func (e *InvalidError) Error() string {
	texts := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		place := p.Place
		if place == "" {
			place = "the document"
		}
		texts[i] = place + ": " + p.Message
	}
	return ErrInvalid.Error() + ": " + strings.Join(texts, "; ")
}

func (*InvalidError) Unwrap() error { return ErrInvalid }

// Document is a parsed policy document.
type Document struct {
	raw      json.RawMessage
	defaults settings
	servers  []*server
}

// settings are what a rule and a default can both say. A zero field is not in the document.
type settings struct {
	verdict     Verdict
	gateTimeout time.Duration
	onTimeout   journal.GateTimeoutAction
	holdFor     time.Duration
}

// over returns s with what it does not say from below.
func (s settings) over(below settings) settings {
	if s.verdict == "" {
		s.verdict = below.verdict
	}
	if s.gateTimeout == 0 {
		s.gateTimeout = below.gateTimeout
	}
	if s.onTimeout == "" {
		s.onTimeout = below.onTimeout
	}
	if s.holdFor == 0 {
		s.holdFor = below.holdFor
	}
	return s
}

var builtIn = settings{verdict: VerdictAllow, gateTimeout: DefaultGateTimeout, onTimeout: journal.GateTimeoutDeny}

// builtInDocument is the document of a workspace that stored none.
const builtInDocument = `{"version":1,"defaults":{"verdict":"allow","effect":"write","gate_timeout":"24h","on_timeout":"deny"},"servers":{}}`

type server struct {
	name     string
	place    string
	defaults settings
	// trusted is trust_annotations: the readOnlyHint of its tools counts (D5).
	trusted bool
	rules   []*Rule
	// err has the problems of the server that are in no rule.
	err error
}

// Rule is one rule of a server.
type Rule struct {
	// Place is where the rule is in the document, such as servers.github.tools[0].
	Place string
	// Idempotent is true for a tool that a user knows is safe to send again (design 3.4).
	Idempotent bool
	// IgnoreArgs are the arguments that the key of a call leaves out (design 2.4).
	IgnoreArgs []Path
	// Undo is the undo declaration as it is in the document, or nil.
	Undo json.RawMessage

	settings
	effect journal.StepEffect
	match  patterns
	when   *condition
	// undo is Undo as Parse read it, or nil, and undoErr has its problems.
	undo    *undoDeclaration
	undoErr error
	// err has the problems of the rule, without those of its undo.
	err error
}

// Conditional reports whether the rule has a when.
func (r *Rule) Conditional() bool { return r.when != nil }

// Rule returns the first rule of the server whose match names the tool, or nil. It does not
// evaluate the when of the rule: the key of a call cannot depend on arguments that it leaves
// out. For the rule that decides about a call, see Evaluate.
func (d *Document) Rule(serverName, tool string) (*Rule, error) {
	s := d.server(serverName)
	if s == nil {
		return nil, nil
	}
	if s.err != nil {
		return nil, s.err
	}
	for _, rule := range s.rules {
		if named, err := rule.names(tool); named || err != nil {
			return rule, err
		}
	}
	return nil, nil
}

// server returns the server with this exact name, or nil.
func (d *Document) server(name string) *server {
	for _, s := range d.servers {
		if s.name == name {
			return s
		}
	}
	return nil
}

// names reports whether the match of the rule names the tool. It fails for a rule with a
// problem that names it, and for one whose match cannot be read: that rule could name it.
func (r *Rule) names(tool string) (bool, error) {
	if r.match != nil && !r.match.matches(tool) {
		return false, nil
	}
	return r.err == nil, r.err
}
