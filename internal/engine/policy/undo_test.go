package policy_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
)

// undoOf returns the undo of a write of the tool x of the server s, whose rule has the
// compensator arguments args.
func undoOf(t *testing.T, args string, w *policy.Write) policy.Undo {
	t.Helper()
	w.Server, w.Tool = "s", "x"
	return parse(t, rule(`"undo": {"tool": "revert", "args": `+args+`}`)).Undo(w)
}

func TestTemplates(t *testing.T) {
	t.Parallel()
	const (
		callArgs = `{"repo": "a/b", "n": 9007199254740993, "f": 1.50, "ok": false, "a key": "k", "a}}b": "c", "list": [{"id": "i0"}, 7],
			"none": null, "blank": " ", "empty": [], "tpl": "{{args.repo}}", "html": "<a> & <b>",
			"cut": "party \ud83c", "deep": [{"k\udf89": 1}], "raw": "` + "\xff" + `", "pair": "\ud83c\udf89"}`
		result = `{"number": 12345678901234567890, "items": [{"id": "r0"}]}`
	)
	tests := []struct {
		args string
		// want are the filled arguments, or with a manual undo a part of its reason.
		want   string
		manual bool
	}{
		{args: `{}`, want: `{}`},
		// One template and no more keeps the type and the digits of the value.
		{args: `{"a": "{{args.n}}", "b": "{{result.number}}"}`, want: `{"a":9007199254740993,"b":12345678901234567890}`},
		{args: `{"a": "{{args.f}}", "b": "{{args.ok}}", "c": "{{args.list[0]}}"}`, want: `{"a":1.50,"b":false,"c":{"id":"i0"}}`},
		{args: `{"a": "{{result}}"}`, want: `{"a":{"items":[{"id":"r0"}],"number":12345678901234567890}}`},
		{args: `{"a": "{{args[\"a key\"]}}", "b": "{{args[\"a}}b\"]}}"}`, want: `{"a":"k","b":"c"}`},
		// In a longer text the value becomes a text.
		{args: `{"a": "{{args.repo}}#{{args.n}}", "b": " {{args.ok}}", "c": "{{args.f}}}}"}`, want: `{"a":"a/b#9007199254740993","b":" false","c":"1.50}}"}`},
		{args: `{"a": "{{args.pair}}"}`, want: `{"a":"🎉"}`},
		// What is no text with a template stays as it is, at any depth.
		{
			args: `{"l": [1, null, true, 10.0, "", ["{{result.items[0].id}}"]], "o": {"p": "{{args.list[1]}}"}, "s": "a}}"}`,
			want: `{"l":[1,null,true,10.0,"",["r0"]],"o":{"p":7},"s":"a}}"}`,
		},
		// A value is never read as a template, and not escaped.
		{args: `{"a": "{{args.tpl}}", "b": "x {{args.tpl}}", "c": "{{args.html}}"}`, want: `{"a":"{{args.repo}}","b":"x {{args.repo}}","c":"<a> & <b>"}`},

		{args: `{"a": "{{result.id}}"}`, manual: true, want: "could not fill the arguments of revert: the result of the call has no value for {{result.id}}."},
		{args: `{"a": "#{{args.no.way}}"}`, manual: true, want: "the arguments of the call have no value for {{args.no.way}}."},
		{args: `{"a": "{{args.list[2]}}"}`, manual: true, want: "have no value for {{args.list[2]}}."},
		{args: `{"a": "{{args.none}}"}`, manual: true, want: "the value of {{args.none}} is null or empty"},
		{args: `{"a": "{{args.blank}}"}`, manual: true, want: "the value of {{args.blank}} is null or empty"},
		{args: `{"a": "{{args.empty}}"}`, manual: true, want: "the value of {{args.empty}} is null or empty"},
		{args: `{"a": "{{args.cut}}"}`, manual: true, want: "the value of {{args.cut}} has a character that is not valid Unicode"},
		{args: `{"a": "#{{args.cut}}"}`, manual: true, want: "the value of {{args.cut}} has a character that is not valid Unicode"},
		{args: `{"a": "{{args.deep}}"}`, manual: true, want: "the value of {{args.deep}} has a character that is not valid Unicode"},
		{args: `{"a": "{{args.raw}}"}`, manual: true, want: "the value of {{args.raw}} has a character that is not valid Unicode"},
		{args: `{"a": "#{{args.list}}"}`, manual: true, want: "{{args.list}} is a list or an object"},
	}
	for _, tt := range tests {
		got := undoOf(t, tt.args, &policy.Write{Args: json.RawMessage(callArgs), Result: json.RawMessage(result)})
		require.NotNil(t, got.Spec, tt.args)
		assert.Equal(t, "s", got.Spec.Server)
		assert.Equal(t, "revert", got.Spec.Tool)
		assert.Equal(t, "servers.s.tools[0]", got.Spec.PolicyRule)
		if tt.manual {
			assert.Equal(t, journal.UndoStateManual, got.State, tt.args)
			assert.Nil(t, got.Args, tt.args)
			assert.Contains(t, got.Spec.Reason, tt.want)
			assert.Contains(t, got.Spec.Reason, "undo it by hand")
			continue
		}
		assert.Equal(t, journal.UndoStateAvailable, got.State, "%s: %s", tt.args, got.Spec.Reason)
		assert.Empty(t, got.Spec.Reason)
		payload, err := journal.PreparePayload(got.Args)
		require.NoError(t, err)
		assert.Equal(t, tt.want, string(payload.Value()), tt.args)
	}
}

// The result of an MCP tool is its structuredContent, or else its first text as JSON. Any other
// result is the value itself.
func TestTheResultOfAWrite(t *testing.T) {
	t.Parallel()
	const manual = ""
	for _, tt := range []struct {
		name, result string
		sdk          bool
		// want is the value of {{result.id}}, or manual with its reason.
		want, reason string
	}{
		{name: "structured", result: `{"structuredContent": {"id": 1}, "content": [{"type": "text", "text": "{\"id\": 2}"}]}`, want: `1`},
		{name: "text", result: `{"structuredContent": null, "content": [{"type": "image", "data": ""}, {"type": "text", "text": " {\"id\": 9007199254740993} "}]}`, want: `9007199254740993`},
		{name: "prose", result: `{"content": [{"type": "text", "text": "Created 12"}]}`, reason: "is not JSON"},
		{name: "JSON and more", result: `{"content": [{"type": "text", "text": "{\"id\": 1} {\"id\": 2}"}]}`, reason: "is not JSON"},
		{name: "the first text only", result: `{"content": [{"type": "text", "text": "Done"}, {"type": "text", "text": "{\"id\": 2}"}]}`, reason: "is not JSON"},
		{name: "no text", result: `{"content": []}`, reason: "has no JSON"},
		{name: "no MCP result", result: `"done"`, reason: "has no JSON"},
		{name: "not in the envelope", result: `{"id": 1, "content": [{"type": "text", "text": "{}"}]}`, reason: "no value for {{result.id}}"},
		{name: "an error", result: `{"isError": true, "structuredContent": {"id": 1}}`, reason: "The tool reported an error"},
		{name: "no error", result: `{"isError": false, "structuredContent": {"id": 1}}`, want: `1`},
		{name: "a key twice", result: `{"structuredContent": {"id": 1, "id": 2}}`, reason: "an object in the result of the call has a key twice"},
		{name: "a key twice in the text", result: `{"content": [{"type": "text", "text": "{\"id\": 1, \"i\\u0064\": 2}"}]}`, reason: "an object in the text of the result of the call has a key twice"},
		{name: "keys and colons in texts", result: `{"structuredContent": {"id": 1, "a:\"b": ": \\", "l": [{"id": 2}, {"id": 3}]}}`, want: `1`},
		{name: "SDK with isError", sdk: true, result: `{"id": 1, "isError": true}`, want: `1`},
		{name: "SDK", sdk: true, result: `{"id": 1, "structuredContent": {"id": 2}}`, want: `1`},
		{name: "SDK text", sdk: true, result: `"{\"id\": 1}"`, reason: "no value for {{result.id}}"},
	} {
		got := undoOf(t, `{"id": "{{result.id}}"}`, &policy.Write{Args: json.RawMessage(`{}`), Result: json.RawMessage(tt.result), MCP: !tt.sdk})
		if tt.want == manual {
			assert.Equal(t, journal.UndoStateManual, got.State, tt.name)
			assert.Contains(t, got.Spec.Reason, tt.reason, tt.name)
			continue
		}
		assert.JSONEq(t, `{"id":`+tt.want+`}`, string(got.Args), tt.name)
		assert.Contains(t, string(got.Args), tt.want, tt.name)
	}
	// Arguments alone need no result.
	unread := func(result string) policy.Undo {
		return undoOf(t, `{"a": "{{args.a}}"}`, &policy.Write{Args: json.RawMessage(`{"a": 1}`), Result: json.RawMessage(result), MCP: true})
	}
	assert.Equal(t, journal.UndoStateAvailable, unread(`{"content": []}`).State)
	// But the result must say for sure that the call did not fail (#782).
	const twice, unclear = "because an object in the result of the call has a key twice", "because its isError is not true or false"
	for _, tt := range []struct{ result, reason string }{
		{`{"isError": true, "isError": false}`, twice},
		{`{"isError": true, "isE\u0072ror": false}`, twice},
		{`{"isError": "true"}`, unclear},
		{`{"isError": 1}`, unclear},
	} {
		got := unread(tt.result)
		assert.Equal(t, journal.UndoStateManual, got.State, tt.result)
		assert.Contains(t, got.Spec.Reason, tt.reason, tt.result)
		// An undo by hand does not depend on it.
		got = parse(t, rule(`"undo": {"manual": "Ask Ann"}`)).Undo(&policy.Write{
			Server: "s", Tool: "x", Args: json.RawMessage(`{}`), Result: json.RawMessage(tt.result), MCP: true,
		})
		assert.Equal(t, "Ask Ann", got.Spec.Instruction, tt.result)
		assert.Empty(t, got.Spec.Reason, tt.result)
	}

}

func TestUndoOfAWrite(t *testing.T) {
	t.Parallel()
	const (
		revert = `"undo": {"tool": "revert", "args": {}}`
		isMain = `"when": {"path": "$.base", "op": "==", "value": "main"}`
	)
	available := policy.Undo{
		State: journal.UndoStateAvailable, Args: json.RawMessage(`{}`),
		Spec: &journal.UndoSpec{Server: "s", Tool: "revert", PolicyRule: "servers.s.tools[0]"},
	}
	with := func(change func(*policy.Undo)) policy.Undo {
		spec := *available.Spec
		u := policy.Undo{State: available.State, Args: available.Args, Spec: &spec}
		change(&u)
		return u
	}
	tools := func(rules string) string { return `{"servers": {"s": {"tools": [` + rules + `]}}}` }
	none := policy.Undo{State: journal.UndoStateNone}
	for _, tt := range []struct {
		name, doc, args string
		isError         bool
		want            policy.Undo
		// reason is a part of the reason of a manual undo.
		reason string
	}{
		{name: "no policy for the server", doc: `{}`, want: none},
		{name: "no rule", doc: tools(`{"match": "y", ` + revert + `}`), want: none},
		{name: "a rule without an undo", doc: tools(`{"match": "x"}, {"match": "*", ` + revert + `}`), want: none},
		{name: "a rule for a read", doc: rule(`"effect": "read", ` + revert), want: none},
		{name: "a tool", doc: rule(revert), want: available},
		{
			name: "idempotent and another server", doc: rule(`"undo": {"tool": "revert", "server": "o", "args": {}, "idempotent": true}`),
			want: with(func(u *policy.Undo) { u.Spec.Server, u.Spec.Idempotent = "o", true }),
		},
		{
			name: "irreversible", doc: rule(`"undo": "irreversible"`), isError: true,
			want: policy.Undo{State: journal.UndoStateIrreversible, Spec: &journal.UndoSpec{PolicyRule: "servers.s.tools[0]"}},
		},
		{
			name: "manual", doc: rule(`"undo": {"manual": "Ask Ann"}`),
			want: policy.Undo{State: journal.UndoStateManual, Spec: &journal.UndoSpec{Instruction: "Ask Ann", PolicyRule: "servers.s.tools[0]"}},
		},
		{
			name: "manual after an error", doc: rule(`"undo": {"manual": "Ask Ann"}`), isError: true, reason: "The tool reported an error",
			want: policy.Undo{State: journal.UndoStateManual, Spec: &journal.UndoSpec{Instruction: "Ask Ann", PolicyRule: "servers.s.tools[0]"}},
		},
		{
			name: "a tool after an error", doc: rule(revert), isError: true, reason: "The tool reported an error",
			want: with(func(u *policy.Undo) { u.State, u.Args = journal.UndoStateManual, nil }),
		},
		{
			name: "the when does not hold", args: `{"base": "dev"}`, doc: tools(`{"match": "x", ` + isMain + `, "undo": "irreversible"}, {"match": "x", ` + revert + `}`),
			want: with(func(u *policy.Undo) { u.Spec.PolicyRule = "servers.s.tools[1]" }),
		},
		{
			name: "the when is unknown", doc: tools(`{"match": "x", ` + isMain + `, "undo": "irreversible"}, {"match": "x", ` + revert + `}`),
			want: policy.Undo{State: journal.UndoStateManual, Spec: &journal.UndoSpec{}}, reason: "cannot tell whether the policy rule servers.s.tools[0]",
		},
		{
			name: "the when is unknown and no other rule", doc: rule(isMain + `, ` + revert),
			want: policy.Undo{State: journal.UndoStateManual, Spec: &journal.UndoSpec{}}, reason: "cannot tell whether",
		},
		{name: "the when is unknown and no undo", doc: rule(isMain), want: none},
		{
			name: "the when is unknown and the same undo", want: available,
			doc: tools(`{"match": "x", ` + isMain + `, ` + revert + `}, {"match": "x", "undo": {"args": {}, "tool": "revert"}}`),
		},
	} {
		if tt.args == "" {
			tt.args = `{}`
		}
		got := parse(t, tt.doc).Undo(&policy.Write{
			Server: "s", Tool: "x", Args: json.RawMessage(tt.args), Result: json.RawMessage(`{}`), IsError: tt.isError,
		})
		if tt.reason != "" && assert.NotNil(t, got.Spec, tt.name) {
			assert.Contains(t, got.Spec.Reason, tt.reason, tt.name)
			got.Spec.Reason = ""
		}
		assert.Equal(t, tt.want, got, tt.name)
	}
}

// When a key of the arguments is there twice, nobody knows which value the tool took: neither for
// a template nor for the when of a rule. An undo that needs no argument is not in doubt.
func TestAnArgumentThatIsThereTwice(t *testing.T) {
	t.Parallel()
	const twice = "an object in the arguments of the call has a key twice"
	for _, tt := range []struct{ rule, reason string }{
		{`"undo": {"tool": "revert", "args": {"a": "{{args.id}}"}}`, twice},
		{`"when": {"path": "$.id", "op": "==", "value": 2}, "undo": {"tool": "revert", "args": {}}`, twice},
		{`"undo": {"tool": "revert", "args": {}}`, ""},
	} {
		got := parse(t, rule(tt.rule)).Undo(&policy.Write{
			Server: "s", Tool: "x", Args: json.RawMessage(`{"id": 1, "id": 2}`), Result: json.RawMessage(`{}`),
		})
		assert.Contains(t, got.Spec.Reason, tt.reason)
		assert.Equal(t, tt.reason != "", got.State == journal.UndoStateManual, tt.rule)
	}
}

// A short document can name a large value many times: the fill stops at the limit.
func TestAnUndoOverTheLimit(t *testing.T) {
	t.Parallel()
	args := json.RawMessage(fmt.Sprintf(`{"a": %q}`, strings.Repeat("a", 1<<20)))
	many := strings.Repeat("{{args.a}}", 10_000)
	for _, undo := range []string{
		`{"a": "` + many + `"}`,
		`{"a": [` + strings.Repeat(`"{{args.a}}",`, 10_000) + `1]}`,
	} {
		got := undoOf(t, undo, &policy.Write{Args: args, Result: json.RawMessage(`{}`)})
		assert.Equal(t, journal.UndoStateManual, got.State)
		assert.Contains(t, got.Spec.Reason, "over 8 MiB")
		assert.Nil(t, got.Args)
	}
}

func TestUndosThatAreRefused(t *testing.T) {
	t.Parallel()
	const at = "servers.s.tools[0].undo"
	args := func(value string) string { return `{"tool": "close", "args": {"a": ` + value + `}}` }
	for _, tt := range []struct{ undo, place, message string }{
		{args(`"{{number}}"`), at + ".args.a", "does not start a template"},
		{args(`"{{ args.a }}"`), at + ".args.a", "without spaces"},
		{args(`"{{args.a"`), at + ".args.a", "does not start a template"},
		{args(`"{{args.}}"`), at + ".args.a", "does not start a template"},
		{args(`"{{args.a|upper}}"`), at + ".args.a", "does not start a template"},
		{args(`"{{argsa}}"`), at + ".args.a", "does not start a template"},
		{args(`"{{$.a}}"`), at + ".args.a", "does not start a template"},
		{args(`"{{args[01]}}"`), at + ".args.a", "does not start a template"},
		{args(`"{{args[99999999999999999999]}}"`), at + ".args.a", "does not start a template"},
		{args(`"{{args[\"a\u200b\"]}}"`), at + ".args.a", "does not start a template"},
		{args(`"{{args.a}} and {{"`), at + ".args.a", "does not start a template"},
		{args(`[1, {"b": "{{no}}"}]`), at + ".args.a[1].b", "does not start a template"},
		{args(`{"{{args.a}}": 1}`), at + `.args.a["{{args.a}}"]`, "a key cannot have a template"},
		{`{"tool": "{{args.a}}", "args": {}}`, at + ".tool", "only the values in args"},
		{`{"tool": "a", "server": "{{args.a}}", "args": {}}`, at + ".server", "only the values in args"},
		{`{"manual": "Close {{result.number}}"}`, at + ".manual", "only the values in args"},
		{`{"tool": "a", "args": {}, "idempotent": "yes"}`, at + ".idempotent", "must be true or false"},
		{`{"manual": "a", "idempotent": true}`, at, "must be"},
		// encoding/json reads what is not Unicode as U+FFFD, so the undo would send another value.
		{args(`"cut \ud83c"`), at + ".args.a", "not valid Unicode"},
		{args(`"cut \ud83c {{args.a}}"`), at + ".args.a", "not valid Unicode"},
		{args(`[{"b": "` + "\xff" + `"}]`), at + ".args.a[0].b", "not valid Unicode"},
		{args(`{"\udf89": 1}`), at + ".args.a[\"\ufffd\"]", "not valid Unicode"},
		{args(`"{{args[\"cut \\ud83c\"]}}"`), at + ".args.a", "not valid Unicode"},
		{args(`"{{result[\"\\ufffd\"]}}"`), at + ".args.a", "not valid Unicode"},
		{`{"tool": "cut\ud83c", "args": {}}`, at + ".tool", "not valid Unicode"},
		{`{"tool": "a", "server": "cut\ud83c", "args": {}}`, at + ".server", "not valid Unicode"},
	} {
		_, err := policy.Parse(json.RawMessage(rule(`"undo": ` + tt.undo)))
		var invalid *policy.InvalidError
		if assert.ErrorAs(t, err, &invalid, tt.undo) && assert.Len(t, invalid.Problems, 1, tt.undo) {
			assert.Equal(t, tt.place, invalid.Problems[0].Place, tt.undo)
			assert.Contains(t, invalid.Problems[0].Message, tt.message, tt.undo)
		}
	}
}

// A stored document can have an undo that this continua cannot read. It fails no call, and the
// write has to be undone by hand.
func TestAStoredUndoWithAProblem(t *testing.T) {
	t.Parallel()
	doc := json.RawMessage(`{"servers": {
		"s": {"tools": [
			{"match": "x", "verdict": "deny", "undo": {"tool": "close", "args": {"a": "{{a | b}}"}}},
			{"match": "y", "verdict": "ask", "undo": "irreversible"},
			{"match": "z", "undo": {"tool": "close", "args": {"a": "cut \ud83c"}}},
			{"match": "m", "undo": {"manual": "Ask Ann \ud83c"}}
		]},
		"broken": {"default": {"verdict": "ask"}}
	}}`)
	d, err := policy.Load(doc)
	require.NoError(t, err)
	assert.Equal(t, policy.VerdictDeny, evaluate(t, d, &policy.Call{Server: "s", Tool: "x"}).Verdict)
	for _, tt := range []struct{ server, tool, reason string }{
		{"s", "x", "cannot read the undo of the policy rule: invalid policy: servers.s.tools[0].undo.args.a"},
		{"s", "y", "cannot read a policy rule that can be for this call: invalid policy: servers.s.tools[1].verdict"},
		{"s", "z", "servers.s.tools[2].undo.args.a: has a character that is not valid Unicode"},
		{"broken", "x", "cannot read the policy of the server broken"},
	} {
		got := d.Undo(&policy.Write{Server: tt.server, Tool: tt.tool, Args: json.RawMessage(`{}`), Result: json.RawMessage(`{}`)})
		assert.Equal(t, journal.UndoStateManual, got.State)
		assert.Contains(t, got.Spec.Reason, tt.reason)
	}
	// A text for a user is not sent to a tool.
	assert.Equal(t, "Ask Ann \ufffd", d.Undo(&policy.Write{Server: "s", Tool: "m", Args: json.RawMessage(`{}`), Result: json.RawMessage(`{}`)}).Spec.Instruction)
	warnings := policy.Warnings(doc)
	assert.Contains(t, warnings[0].Message, "undone by hand")
	assert.Contains(t, warnings[1].Message, "the calls that need it fail")
}

// SQLite checks the document with json_valid, which reads at most 1000 levels.
func TestADeepDocument(t *testing.T) {
	t.Parallel()
	deep := func(lists int) json.RawMessage {
		return json.RawMessage(rule(`"undo": {"tool": "close", "args": {"a": ` + strings.Repeat("[", lists) + strings.Repeat("]", lists) + `}}`))
	}
	const around = 7 // the levels of the document around the value
	doc, err := policy.Parse(deep(1000 - around))
	require.NoError(t, err)
	engine, _ := newEngine(t)
	stored, err := policy.Put(t.Context(), engine, 0, doc)
	require.NoError(t, err)
	assert.Equal(t, int64(1), stored.Version)
	_, err = policy.Parse(deep(1001 - around))
	require.ErrorIs(t, err, policy.ErrInvalid)
	assert.ErrorContains(t, err, "deeper than 1000 levels")
}
