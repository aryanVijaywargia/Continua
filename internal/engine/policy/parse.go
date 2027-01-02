package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// MaxDocumentBytes bounds a document that a user stores. The engine reads the policy of a run
// for its calls, and a policy that people write is far smaller.
const MaxDocumentBytes = 1 << 20

// maxDocumentDepth is how deep the lists and objects of a document can nest. The json_valid check
// of its column in SQLite refuses more than 1000 levels.
const maxDocumentDepth = 1000

// notUnicode is the problem of a text that encoding/json reads with U+FFFD in place of a lone
// surrogate or of bytes that are not UTF-8: the undo would then send another value.
const notUnicode = "has a character that is not valid Unicode, or U+FFFD in its place"

// The bounds of a gate_timeout and of a hold_for.
const (
	minWait        = time.Second
	maxGateTimeout = 30 * 24 * time.Hour
	maxHoldFor     = 24 * time.Hour
)

// Parse reads a document that a user wants to store. The error is an InvalidError with every
// problem.
func Parse(raw json.RawMessage) (*Document, error) {
	if len(raw) > MaxDocumentBytes {
		return nil, &InvalidError{Problems: []Problem{{Message: fmt.Sprintf("is %d bytes, over the limit of 1 MiB", len(raw))}}}
	}
	if json.Valid(raw) && journal.NestsDeeper(raw, maxDocumentDepth) {
		return nil, &InvalidError{Problems: []Problem{{Message: "has lists and objects that nest deeper than 1000 levels"}}}
	}
	d, p := parse(raw, false)
	if len(*p.all) > 0 {
		return nil, &InvalidError{Problems: *p.all}
	}
	return d, nil
}

// Load reads the document of a stored version. It fails only when the document or its defaults
// cannot be read: a problem in a server or a rule fails the calls that need it.
func Load(raw json.RawMessage) (*Document, error) {
	d, p := parse(raw, true)
	return d, p.err()
}

func parse(raw json.RawMessage, stored bool) (*Document, *parser) {
	p := &parser{stored: stored, all: &[]Problem{}}
	d := &Document{raw: raw}
	if !json.Valid(raw) {
		p.fail("", "is not JSON")
		return d, p
	}
	p.object("", raw, fields{
		"version": func(place string, raw json.RawMessage) {
			if string(raw) != "1" {
				p.fail(place, "must be 1, the only version of the format")
			}
		},
		"defaults": func(place string, raw json.RawMessage) { d.defaults = p.defaults(place, raw) },
		"servers": func(place string, raw json.RawMessage) {
			for _, m := range p.members(place, raw) {
				d.servers = append(d.servers, p.part().server(m.key, inside(place, m.key), m.value))
			}
		},
	})
	return d, p
}

// parser collects the problems of a document.
type parser struct {
	// stored is true for a stored version. A null when is then no condition, as the engine
	// read it before Parse refused it.
	stored bool
	// all has the problems of the whole document, and own those of the part that this parser
	// reads: the document without its servers, a server without its rules, or a rule.
	all *[]Problem
	own []Problem
}

// part returns a parser for a part of the document that fails on its own.
func (p *parser) part() *parser { return &parser{stored: p.stored, all: p.all} }

func (p *parser) fail(place, format string, args ...any) {
	problem := Problem{Place: place, Message: fmt.Sprintf(format, args...)}
	p.own = append(p.own, problem)
	*p.all = append(*p.all, problem)
}

// err returns the problems of the part, or nil.
func (p *parser) err() error {
	if len(p.own) == 0 {
		return nil
	}
	return &InvalidError{Problems: p.own}
}

var plainKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// inside returns the place of a key of the object at place.
func inside(place, key string) string {
	switch {
	case !plainKey.MatchString(key):
		return place + "[" + strconv.Quote(key) + "]"
	case place == "":
		return key
	}
	return place + "." + key
}

// element returns the place of an element of the list at place.
func element(place string, i int) string { return fmt.Sprintf("%s[%d]", place, i) }

type member struct {
	key   string
	value json.RawMessage
}

// members returns the members of a JSON object in order, or nil for another value.
// encoding/json would take the last of two members with one key, and a key in another case,
// without a word.
func (p *parser) members(place string, raw json.RawMessage) []member {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		p.fail(place, "must be an object")
		return nil
	}
	list := []member{}
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		var value json.RawMessage
		if err == nil {
			err = decoder.Decode(&value)
		}
		if err != nil {
			p.fail(place, "cannot be read: %v", err)
			return nil
		}
		key := token.(string) // the token before a value of an object
		if seen[key] {
			p.fail(inside(place, key), "is there twice")
			continue
		}
		seen[key] = true
		list = append(list, member{key, value})
	}
	return list
}

// fields are the functions that read the fields of an object.
type fields map[string]func(place string, raw json.RawMessage)

// object reads an object that has only the known fields, and returns the names of those that it
// has, or nil for another value.
func (p *parser) object(place string, raw json.RawMessage, known fields) (present map[string]bool) {
	members := p.members(place, raw)
	if members == nil {
		return nil
	}
	present = map[string]bool{}
	for _, m := range members {
		read, ok := known[m.key]
		if !ok {
			p.fail(inside(place, m.key), "unknown field; the fields here are %s", strings.Join(slices.Sorted(maps.Keys(known)), ", "))
			continue
		}
		present[m.key] = true
		read(inside(place, m.key), m.value)
	}
	return present
}

// array returns the elements of a JSON array that is not empty.
func (p *parser) array(place string, raw json.RawMessage) []json.RawMessage {
	list, ok := value[[]json.RawMessage](p, place, raw, "a list")
	if ok && len(list) == 0 {
		p.fail(place, "must not be empty")
	}
	return list
}

// value reads a JSON value of the type T, which want names. null has no type.
func value[T any](p *parser, place string, raw json.RawMessage, want string) (v T, ok bool) {
	if string(raw) == "null" || json.Unmarshal(raw, &v) != nil {
		p.fail(place, "must be %s", want)
		return v, false
	}
	return v, true
}

// oneOf reads one of the allowed strings.
func oneOf[T ~string](p *parser, place string, raw json.RawMessage, allowed ...T) T {
	names := make([]string, len(allowed))
	for i, name := range allowed {
		names[i] = string(name)
	}
	want := "one of " + strings.Join(names, ", ")
	text, ok := value[T](p, place, raw, want)
	if ok && !slices.Contains(allowed, text) {
		p.fail(place, "must be %s", want)
		return ""
	}
	return text
}

// settings returns the fields that fill s.
func (p *parser) settings(s *settings) fields {
	return fields{
		"verdict": func(place string, raw json.RawMessage) {
			s.verdict = oneOf(p, place, raw, VerdictAllow, VerdictDeny, VerdictRequireApproval)
		},
		"gate_timeout": func(place string, raw json.RawMessage) { s.gateTimeout = p.wait(place, raw, maxGateTimeout) },
		"hold_for":     func(place string, raw json.RawMessage) { s.holdFor = p.wait(place, raw, maxHoldFor) },
		"on_timeout": func(place string, raw json.RawMessage) {
			s.onTimeout = oneOf(p, place, raw, journal.GateTimeoutDeny, journal.GateTimeoutAllow)
		},
	}
}

// wait reads a duration from minWait to longest, or returns 0.
func (p *parser) wait(place string, raw json.RawMessage, longest time.Duration) time.Duration {
	const want = `a duration such as "30m" or "24h"`
	text, ok := value[string](p, place, raw, want)
	if !ok {
		return 0
	}
	wait, err := time.ParseDuration(text)
	switch {
	case err != nil:
		p.fail(place, "must be %s", want)
	case wait < minWait || wait > longest:
		p.fail(place, "must be from 1s to %.0fh", longest.Hours())
	default:
		return wait
	}
	return 0
}

// defaults reads the defaults of the document or of a server.
func (p *parser) defaults(place string, raw json.RawMessage) settings {
	var s settings
	known := p.settings(&s)
	known["effect"] = func(place string, raw json.RawMessage) {
		if string(raw) != `"write"` {
			p.fail(place, "must be write: only a rule can say that a tool is a read")
		}
	}
	p.object(place, raw, known)
	return s
}

func (p *parser) server(name, place string, raw json.RawMessage) *server {
	s := &server{name: name, place: place}
	if name == "" {
		p.fail(place, "a server needs a name")
	}
	p.object(place, raw, fields{
		"default": func(place string, raw json.RawMessage) { s.defaults = p.defaults(place, raw) },
		"trust_annotations": func(place string, raw json.RawMessage) {
			s.trusted, _ = value[bool](p, place, raw, "true or false")
		},
		"tools": func(place string, raw json.RawMessage) {
			rules, _ := value[[]json.RawMessage](p, place, raw, "a list of rules")
			for i, rule := range rules {
				s.rules = append(s.rules, p.part().rule(element(place, i), rule))
			}
		},
	})
	s.err = p.err()
	return s
}

func (p *parser) rule(place string, raw json.RawMessage) *Rule {
	r := &Rule{Place: place}
	known := p.settings(&r.settings)
	known["match"] = func(place string, raw json.RawMessage) { r.match = p.patterns(place, raw) }
	known["when"] = func(place string, raw json.RawMessage) {
		if p.stored && string(raw) == "null" {
			return
		}
		r.when = p.condition(place, raw)
	}
	known["effect"] = func(place string, raw json.RawMessage) {
		r.effect = oneOf(p, place, raw, journal.StepEffectRead, journal.StepEffectWrite)
	}
	known["idempotent"] = func(place string, raw json.RawMessage) {
		r.Idempotent, _ = value[bool](p, place, raw, "true or false")
	}
	known["ignore_args"] = func(place string, raw json.RawMessage) {
		for i, text := range p.array(place, raw) {
			r.IgnoreArgs = append(r.IgnoreArgs, p.path(element(place, i), text))
		}
	}
	known["undo"] = func(place string, raw json.RawMessage) {
		part := p.part()
		r.Undo, r.undo = raw, part.undo(place, raw)
		r.undoErr = part.err()
	}
	if present := p.object(place, raw, known); present != nil && !present["match"] {
		p.fail(place, "needs match, the names of its tools")
	}
	matchPlace := inside(place, "match")
	if slices.ContainsFunc(p.own, func(problem Problem) bool { return problem.Place == matchPlace }) {
		r.match = nil // also when match is there twice: the rule can be for the tools of each
	}
	r.err = p.err()
	return r
}

func (p *parser) patterns(place string, raw json.RawMessage) patterns {
	text, ok := value[string](p, place, raw, `a text such as "merge" or "get_*|list_*"`)
	if !ok {
		return nil
	}
	list, err := parsePatterns(text)
	if err != nil {
		p.fail(place, "%v", err)
	}
	return list
}

func (p *parser) path(place string, raw json.RawMessage) Path {
	text, ok := value[string](p, place, raw, `an argument path such as $.key, $.list[0] or $["a key"]`)
	if !ok {
		return nil
	}
	path, err := ParsePath(text)
	if err != nil {
		p.fail(place, "%v", err)
	}
	return path
}

// condition reads a when: one comparison, or a list of them in all or any.
func (p *parser) condition(place string, raw json.RawMessage) *condition {
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(raw, &keys) // comparison reports a when that is no object
	_, hasAll := keys["all"]
	_, hasAny := keys["any"]
	c := &condition{any: hasAny}
	if !hasAll && !hasAny {
		c.comparisons = []comparison{p.comparison(place, raw)}
		return c
	}
	group := func(place string, raw json.RawMessage) {
		for i, item := range p.array(place, raw) {
			c.comparisons = append(c.comparisons, p.comparison(element(place, i), item))
		}
	}
	p.object(place, raw, fields{"all": group, "any": group})
	if hasAll && hasAny {
		p.fail(place, "has all and any; use one of them")
	}
	return c
}

func (p *parser) comparison(place string, raw json.RawMessage) comparison {
	var c comparison
	var operand json.RawMessage
	present := p.object(place, raw, fields{
		"path":  func(place string, raw json.RawMessage) { c.path = p.path(place, raw) },
		"op":    func(place string, raw json.RawMessage) { c.op = oneOf(p, place, raw, operators...) },
		"value": func(_ string, raw json.RawMessage) { operand = raw },
	})
	if present == nil {
		return c
	}
	// A stored document keeps its meaning: else each call that needs the rule would fail.
	if v, err := decode(raw); !p.stored && (c.path.hasReplacement() || err == nil && hasReplacement(v)) {
		p.fail(place, notUnicode)
	}
	for _, name := range []string{"path", "op"} {
		if !present[name] {
			p.fail(place, "needs %s", name)
		}
	}
	switch {
	case present["value"]:
		p.operands(&c, inside(place, "value"), operand)
	case c.op == opExists:
		c.operands = []any{true}
	case c.op != "":
		p.fail(place, "needs value")
	}
	return c
}

// operands reads the value of a comparison for its op.
func (p *parser) operands(c *comparison, place string, raw json.RawMessage) {
	switch c.op {
	case "": // the op has a problem, and what value must be depends on it
	case opMatches:
		c.patterns = p.patterns(place, raw)
	case opExists:
		want, _ := value[bool](p, place, raw, "true or false")
		c.operands = []any{want}
	case opIn, opNotIn:
		for i, item := range p.array(place, raw) {
			operand, err := parseOperand(item)
			if err == nil && i > 0 && c.operands[0] != nil && reflect.TypeOf(operand) != reflect.TypeOf(c.operands[0]) {
				err = errors.New("must have the type of the first value")
			}
			if err != nil {
				p.fail(element(place, i), "%v", err)
			}
			c.operands = append(c.operands, operand)
		}
	default:
		operand, err := parseOperand(raw)
		_, isNumber := operand.(*big.Rat)
		if err == nil && !isNumber && (c.op != opEqual && c.op != opNotEqual) {
			err = errors.New("must be a number")
		}
		if err != nil {
			p.fail(place, "%v", err)
		}
		c.operands = []any{operand}
	}
}

// parseOperand reads a string, a number or a boolean.
func parseOperand(raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var v any
	if err := decoder.Decode(&v); err != nil {
		return nil, err
	}
	switch v := v.(type) {
	case string, bool:
		return v, nil
	case json.Number:
		if number, ok := rational(v); ok {
			return number, nil
		}
		return nil, errors.New("is a number out of range")
	}
	return nil, errors.New("must be a string, a number, true or false")
}

// undo reads an undo declaration (design 5.1).
func (p *parser) undo(place string, raw json.RawMessage) *undoDeclaration {
	const shape = `must be "irreversible", {manual: TEXT} or {tool, server, args, idempotent}`
	if raw[0] != '{' {
		if string(raw) != undoIrreversible {
			p.fail(place, shape)
		}
		return &undoDeclaration{}
	}
	u := &undoDeclaration{}
	text := func(into *string) func(string, json.RawMessage) {
		return func(place string, raw json.RawMessage) {
			var ok bool
			*into, ok = value[string](p, place, raw, "a text")
			switch {
			case ok && strings.TrimSpace(*into) == "":
				p.fail(place, "must not be empty")
			case strings.Contains(*into, templateStart):
				p.fail(place, "must not have {{: only the values in args can have templates")
			case into != &u.manual && strings.ContainsRune(*into, utf8.RuneError):
				p.fail(place, notUnicode)
			}
		}
	}
	present := p.object(place, raw, fields{
		"manual": text(&u.manual), "tool": text(&u.tool), "server": text(&u.server),
		"idempotent": func(place string, raw json.RawMessage) {
			u.idempotent, _ = value[bool](p, place, raw, "true or false")
		},
		"args": func(place string, raw json.RawMessage) {
			if raw[0] != '{' {
				p.fail(place, "must be an object")
				return
			}
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			u.args = p.undoArgs(place, decoder)
		},
	})
	switch {
	case present["manual"] == present["tool"], present["manual"] && len(present) > 1:
		p.fail(place, shape)
	case present["tool"] && !present["args"]:
		p.fail(place, "needs args, the arguments of the tool; {} is none")
	}
	return u
}

// undoArgs reads the next value of the decoder, in the arguments of an undo: a template in place
// of each text that has one. It reports each key that is twice in one object.
func (p *parser) undoArgs(place string, decoder *json.Decoder) any {
	token, err := decoder.Token()
	if err != nil {
		p.fail(place, "cannot be read: %v", err)
		return nil
	}
	var read any
	switch token {
	case json.Delim('['):
		list := []any{}
		for i := 0; decoder.More(); i++ {
			list = append(list, p.undoArgs(element(place, i), decoder))
		}
		read = list
	case json.Delim('{'):
		object := map[string]any{}
		for decoder.More() {
			token, _ := decoder.Token() // parse checked that the document is JSON
			key := fmt.Sprint(token)
			keyPlace := inside(place, key)
			if _, twice := object[key]; twice {
				p.fail(keyPlace, "is there twice")
			}
			if strings.Contains(key, templateStart) {
				p.fail(keyPlace, "must not have {{: a key cannot have a template")
			}
			if strings.ContainsRune(key, utf8.RuneError) {
				p.fail(keyPlace, notUnicode)
			}
			object[key] = p.undoArgs(keyPlace, decoder)
		}
		read = object
	default:
		text, ok := token.(string)
		if strings.ContainsRune(text, utf8.RuneError) {
			p.fail(place, notUnicode)
		}
		if !ok || !strings.Contains(text, templateStart) {
			return token
		}
		t, err := parseTemplate(text)
		if err != nil {
			p.fail(place, "%v", err)
		}
		return t
	}
	_, _ = decoder.Token() // the end of the object or the list
	return read
}

// undoIrreversible is the undo of a tool that nothing can undo.
const undoIrreversible = `"irreversible"`
