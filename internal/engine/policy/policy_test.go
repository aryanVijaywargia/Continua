package policy_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
)

func parse(t *testing.T, doc string) *policy.Document {
	t.Helper()
	d, err := policy.Parse(json.RawMessage(doc))
	require.NoError(t, err)
	return d
}

func evaluate(t *testing.T, d *policy.Document, c *policy.Call) policy.Decision {
	t.Helper()
	if c.Args == nil {
		c.Args = json.RawMessage(`{}`)
	}
	decision, err := d.Evaluate(c)
	require.NoError(t, err)
	return decision
}

func place(d *policy.Decision) string {
	if d.Rule == nil {
		return ""
	}
	return d.Rule.Place
}

// The three values that a condition can have.
const (
	holds   = "holds"
	fails   = "does not hold"
	unknown = "cannot be evaluated"
)

// valueOf returns the value of the condition for the arguments. A deny with the condition is
// followed by a rule that allows, and an allow by one that denies: a condition that cannot be
// evaluated gives the stricter verdict in both.
func valueOf(t *testing.T, when, args string) string {
	t.Helper()
	d := parse(t, fmt.Sprintf(`{"servers": {
		"denies": {"tools": [{"match": "x", "verdict": "deny", "when": %s}, {"match": "x", "verdict": "allow"}]},
		"allows": {"tools": [{"match": "x", "verdict": "allow", "when": %s}, {"match": "x", "verdict": "deny"}]}
	}}`, when, when))
	denies := evaluate(t, d, &policy.Call{Server: "denies", Tool: "x", Args: json.RawMessage(args)}).Verdict == policy.VerdictDeny
	allows := evaluate(t, d, &policy.Call{Server: "allows", Tool: "x", Args: json.RawMessage(args)}).Verdict == policy.VerdictAllow
	switch {
	case denies && allows:
		return holds
	case !denies && !allows:
		return fails
	}
	require.True(t, denies && !allows, "a condition that cannot be evaluated must not weaken a rule")
	return unknown
}

func TestOperators(t *testing.T) {
	t.Parallel()
	const large = "9007199254740993" // as a double it is 9007199254740992
	tests := []struct {
		op, value string
		// args are the values of $.v and what the comparison is for them. "" is no $.v.
		args map[string]string
	}{
		{"==", `"main"`, map[string]string{
			`"main"`: holds, `"Main"`: fails, `"dev"`: fails, ``: unknown, `null`: unknown, `1`: unknown, `["main"]`: unknown, `{}`: unknown,
		}},
		{"!=", `"main"`, map[string]string{`"main"`: fails, `"dev"`: holds, ``: unknown, `null`: unknown, `1`: unknown}},
		{"==", `5`, map[string]string{`5`: holds, `5.0`: holds, `50e-1`: holds, `6`: fails, `"5"`: unknown, `true`: unknown}},
		{"!=", `5`, map[string]string{`5`: fails, `6`: holds, `"5"`: unknown}},
		{"==", `true`, map[string]string{`true`: holds, `false`: fails, `"true"`: unknown, `1`: unknown}},
		{"==", large, map[string]string{large: holds, `9007199254740992`: fails, large + `.5`: fails}},
		{"!=", large, map[string]string{large: fails, `9007199254740992`: holds}},
		{">", large, map[string]string{large: fails, `9007199254740992`: fails, `9007199254740994`: holds}},
		{">", `100`, map[string]string{
			`100`: fails, `100.01`: holds, `1e3`: holds, `-101`: fails, ``: unknown, `"200"`: unknown, `null`: unknown, `[200]`: unknown,
			`1e999999999`: unknown, `1e99999999999999999999`: unknown, strings.Repeat("9", 1001): unknown,
		}},
		{">=", `100`, map[string]string{`100`: holds, `99.99`: fails, `101`: holds, ``: unknown, `"100"`: unknown}},
		{"<", `100`, map[string]string{`100`: fails, `99`: holds, `-1e5`: holds, ``: unknown, `"1"`: unknown}},
		{"<=", `100`, map[string]string{`100`: holds, `100.5`: fails, ``: unknown, `false`: unknown}},
		{"in", `["main", "release"]`, map[string]string{`"release"`: holds, `"dev"`: fails, ``: unknown, `null`: unknown, `1`: unknown}},
		{"in", `[1, ` + large + `]`, map[string]string{`1.0`: holds, large: holds, `9007199254740992`: fails, `"1"`: unknown}},
		{"not_in", `["main", "release"]`, map[string]string{`"release"`: fails, `"dev"`: holds, ``: unknown, `null`: unknown, `1`: unknown}},
		{"matches", `"/etc/*|*.key"`, map[string]string{
			`"/etc/passwd"`: holds, `"/home/a.key"`: holds, `"/home/a"`: fails, `"x/etc/a"`: fails, ``: unknown, `5`: unknown,
		}},
		{"exists", `true`, map[string]string{`1`: holds, `null`: holds, `false`: holds, ``: fails}},
		{"exists", `false`, map[string]string{`1`: fails, `null`: fails, ``: holds}},
	}
	for _, tt := range tests {
		t.Run(tt.op+" "+tt.value, func(t *testing.T) {
			t.Parallel()
			when := fmt.Sprintf(`{"path": "$.v", "op": %q, "value": %s}`, tt.op, tt.value)
			for value, want := range tt.args {
				args := `{}`
				if value != "" {
					args = `{"v": ` + value + `}`
				}
				assert.Equal(t, want, valueOf(t, when, args), args)
			}
		})
	}
	assert.Equal(t, holds, valueOf(t, `{"path": "$.v", "op": "exists"}`, `{"v": 1}`), "exists without a value is true")
}

func TestAllAndAny(t *testing.T) {
	t.Parallel()
	// The argument a makes its comparison hold with 1 and fail with 0. Without it, the
	// comparison cannot be evaluated.
	const comparisons = `[{"path": "$.a", "op": "==", "value": 1}, {"path": "$.b", "op": "==", "value": 1}]`
	tests := []struct{ args, all, any string }{
		{`{"a": 1, "b": 1}`, holds, holds},
		{`{"a": 1, "b": 0}`, fails, holds},
		{`{"a": 0, "b": 1}`, fails, holds},
		{`{"a": 0, "b": 0}`, fails, fails},
		{`{"a": 1}`, unknown, holds},
		{`{"b": 1}`, unknown, holds},
		{`{"a": 0}`, fails, unknown},
		{`{"b": 0}`, fails, unknown},
		{`{}`, unknown, unknown},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.all, valueOf(t, `{"all": `+comparisons+`}`, tt.args), "all of %s", tt.args)
		assert.Equal(t, tt.any, valueOf(t, `{"any": `+comparisons+`}`, tt.args), "any of %s", tt.args)
	}
	one := `{"all": [{"path": "$.a", "op": "==", "value": 1}]}`
	assert.Equal(t, holds, valueOf(t, one, `{"a": 1}`))
	assert.Equal(t, fails, valueOf(t, one, `{"a": 2}`))
}

func TestPathsAndArguments(t *testing.T) {
	t.Parallel()
	tests := []struct{ path, args, want string }{
		{"$.a.b", `{"a": {"b": 1}}`, holds},
		{"$.a[1].b", `{"a": [0, {"b": 1}]}`, holds},
		{"$[0]", `[1]`, holds},
		{"$.a[2]", `{"a": [1]}`, unknown},
		{"$.a.b", `{"a": 1}`, unknown},
		{"$.a", `{"A": 1}`, unknown},
		{`$.dry-run_2["é"]`, `{"dry-run_2": {"é": 1}}`, holds},
		{`$["a\ufe0f"]`, `{"a\ufe0f": 1}`, holds},
		{`$["a\ufe0f"]`, `{"a": 1}`, unknown},
		{`$["dry.run"]`, `{"dry.run": 1}`, holds},
		{`$["dry.run"]`, `{"dry": {"run": 1}}`, unknown},
		{`$.a["b [c]\"\u00e9"][0].d`, `{"a": {"b [c]\"é": [{"d": 1}]}}`, holds},
		{`$["force "]`, `{"force": 1}`, unknown},
		{`$[""]`, `{"": 1}`, holds},
		// Arguments that are no object have no key.
		{"$.a", `null`, unknown},
		{"$.a", `[1]`, unknown},
		{"$.a", `"a"`, unknown},
		// Programs do not agree on which value of a repeated key counts.
		{"$.a", `{"a": 1, "a": 2}`, unknown},
		{"$.a", `{"a": 2, "a": 1}`, unknown},
		{"$.a", `{"a": 1, "b": {"c": 1, "c": 2}}`, unknown},
		{"$.a", `{"a": 1, "b": "x: {y: 1}"}`, holds},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, valueOf(t, fmt.Sprintf(`{"path": %q, "op": "==", "value": 1}`, tt.path), tt.args), "%s of %s", tt.path, tt.args)
	}
	_, err := parse(t, `{}`).Evaluate(&policy.Call{Server: "s", Tool: "x", Args: json.RawMessage(`{`)})
	assert.ErrorContains(t, err, "decode the arguments")
}

func TestParsePathRefuses(t *testing.T) {
	t.Parallel()
	for _, invalid := range []string{"", "$", "a", "$.", "$..a", "$a", "$[]", "$[-1]", "$[x]", "$[1", "$.a[1]b", "$.*", "$.a[*]", "$['a']",
		"$.force ", " $.force", `$."dry.run"`, "$.'force'", "$.opts*", "$.a]", "$.a b", "$.a\u200b", "$.force\ufe0f", "$.force\u3164", "$.é", "$.e\u0301", "$[\"force\ufe0f\"]", "$[\"force\u3164\"]", "$[\"a\u200b\"]", "$[\"a\u00a0b\"]",
		"$.a$b", "$.a|b", "$[01]", "$[+1]", "$[-0]", "$[ 1]", "$[1 ]",
		"$[99999999999999999999]", `$["a"`, `$["a]`, `$["a"b]`, `$["a" ]`, `$[ "a"]`, `$["a\q"]`, `$["a","b"]`, `$.["a"]`, `$["a"]b`} {
		_, err := policy.ParsePath(invalid)
		assert.Error(t, err, invalid)
	}
}

// The text of a path is one that ParsePath reads as the same path: a shim gets it so.
func TestThePathAsText(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"$.a":                     "$.a",
		"$.meta.request_id":       "$.meta.request_id",
		"$.items[0].x-1":          "$.items[0].x-1",
		`$["a"]`:                  "$.a",
		`$["a.b"][2].c`:           `$["\u0061\u002e\u0062"][2].c`,
		`$["\n\"\\\u200b\u00e9"]`: `$["\u000a\u0022\u005c\u200b\u00e9"]`,
		`$["\ud83d\ude00"]`:       `$["\ud83d\ude00"]`,
		`$[""]`:                   `$[""]`,
	} {
		path, err := policy.ParsePath(text)
		require.NoError(t, err, text)
		assert.Equal(t, want, path.String())
		again, err := policy.ParsePath(path.String())
		require.NoError(t, err, path.String())
		assert.Equal(t, path, again)
	}
}

func TestMatch(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		match, tool string
		want        bool
	}{
		{"merge", "merge", true},
		{"merge", "merge_pr", false},
		{"merge", "Merge", false},
		{"get_*|list_*", "list_issues", true},
		{"get_*|list_*", "create_issue", false},
		{"get_*|list_*", "forget_all", false},
		{"get_*", "get_", true},
		{"*", "anything", true},
		{"*", "files/read a", true},
		{"*_issue", "create_issue", true},
		{"*_issue", "create_issues", false},
		{"a*b*c", "a_b_b_c", true},
		{"a*b*c", "ac_b", false},
		{"a*a", "a", false},
		{"**", "x", true},
	} {
		doc, err := json.Marshal(map[string]any{"servers": map[string]any{"s": map[string]any{"tools": []any{map[string]any{"match": tt.match}}}}})
		require.NoError(t, err)
		rule, err := parse(t, string(doc)).Rule("s", tt.tool)
		require.NoError(t, err)
		assert.Equal(t, tt.want, rule != nil, "%s %s", tt.match, tt.tool)
	}
}

// ladder has a rule for each step of the order: rules, the default of the server, defaults.
const ladder = `{
	"version": 1,
	"defaults": {"verdict": "require_approval", "effect": "write", "gate_timeout": "2h", "on_timeout": "deny"},
	"servers": {
		"github": {
			"default": {"verdict": "allow", "gate_timeout": "1h"},
			"tools": [
				{"match": "get_*|list_*", "effect": "read"},
				{"match": "merge", "verdict": "deny", "when": {"path": "$.base", "op": "==", "value": "main"}, "undo": "irreversible"},
				{"match": "merge", "verdict": "require_approval", "gate_timeout": "30m", "on_timeout": "allow"},
				{"match": "*", "verdict": "deny", "when": {"path": "$.force", "op": "exists"}},
				{"match": "merge|close", "verdict": "allow"}
			]
		},
		"payments": {},
		"my.server": {"tools": [{"match": "*", "verdict": "deny"}]}
	}
}`

func TestFirstMatchAndDefaults(t *testing.T) {
	t.Parallel()
	const write, read, deny = journal.StepEffectWrite, journal.StepEffectRead, journal.GateTimeoutDeny
	tests := []struct {
		name, server, tool, args string
		want                     policy.Decision
		place                    string
	}{
		{
			"a rule without a verdict has the default of its server", "github", "get_issue", `{}`,
			policy.Decision{Verdict: policy.VerdictAllow, Effect: read}, "servers.github.tools[0]",
		},
		{
			"the first rule wins", "github", "merge", `{"base": "main", "force": 1}`,
			policy.Decision{Verdict: policy.VerdictDeny, Effect: write}, "servers.github.tools[1]",
		},
		{
			"a rule with a when that does not hold does not match", "github", "merge", `{"base": "dev", "force": 1}`,
			policy.Decision{Verdict: policy.VerdictRequireApproval, Effect: write, GateTimeout: 30 * time.Minute, OnTimeout: journal.GateTimeoutAllow},
			"servers.github.tools[2]",
		},
		{
			"a later rule", "github", "close", `{}`,
			policy.Decision{Verdict: policy.VerdictAllow, Effect: write}, "servers.github.tools[4]",
		},
		{
			"no rule: the default of the server over defaults", "github", "create", `{}`,
			policy.Decision{Verdict: policy.VerdictAllow, Effect: write}, "",
		},
		{
			"a server that says nothing", "payments", "refund", `{}`,
			policy.Decision{Verdict: policy.VerdictRequireApproval, Effect: write, GateTimeout: 2 * time.Hour, OnTimeout: deny}, "",
		},
		{
			"an unknown server", "gitlab", "merge", `{}`,
			policy.Decision{Verdict: policy.VerdictRequireApproval, Effect: write, GateTimeout: 2 * time.Hour, OnTimeout: deny}, "",
		},
		{
			"the name of a server is exact", "GitHub", "get_issue", `{}`,
			policy.Decision{Verdict: policy.VerdictRequireApproval, Effect: write, GateTimeout: 2 * time.Hour, OnTimeout: deny}, "",
		},
		{
			"the place of a server with a dot", "my.server", "x", `{}`,
			policy.Decision{Verdict: policy.VerdictDeny, Effect: write}, `servers["my.server"].tools[0]`,
		},
	}
	d := parse(t, ladder)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := evaluate(t, d, &policy.Call{Server: tt.server, Tool: tt.tool, Args: json.RawMessage(tt.args)})
			assert.Equal(t, tt.place, place(&got))
			got.Rule = nil
			assert.Equal(t, tt.want, got)
		})
	}
	got := evaluate(t, parse(t, `{}`), &policy.Call{Server: "s", Tool: "x"})
	assert.Equal(t, policy.Decision{Verdict: policy.VerdictAllow, Effect: write}, got,
		"the built-in default")
}

// When it is not known whether a rule applies, each part of the decision is the stricter one.
func TestARuleThatMayApplyNeverWeakensTheDecision(t *testing.T) {
	t.Parallel()
	const when = `"when": {"path": "$.v", "op": "!=", "value": 1}`
	tests := []struct {
		name, server string
		want         policy.Decision
		place        string
	}{
		{
			"an approval in place of the deny of the server", `{"default": {"verdict": "deny"}, "tools": [{"match": "x", "verdict": "require_approval", ` + when + `}]}`,
			policy.Decision{Verdict: policy.VerdictDeny, Effect: journal.StepEffectWrite}, "",
		},
		{
			"an approval in place of an allow", `{"tools": [{"match": "x", "verdict": "require_approval", "gate_timeout": "1h", "on_timeout": "allow", ` + when + `}]}`,
			policy.Decision{Verdict: policy.VerdictRequireApproval, Effect: journal.StepEffectWrite, GateTimeout: time.Hour, OnTimeout: journal.GateTimeoutAllow},
			"servers.s.tools[0]",
		},
		{
			"a read", `{"tools": [{"match": "x", "effect": "read", ` + when + `}]}`,
			policy.Decision{Verdict: policy.VerdictAllow, Effect: journal.StepEffectWrite}, "",
		},
		{
			"two such rules", `{"tools": [{"match": "x", "verdict": "require_approval", ` + when + `}, {"match": "x", "verdict": "deny", ` + when + `}, {"match": "x"}]}`,
			policy.Decision{Verdict: policy.VerdictDeny, Effect: journal.StepEffectWrite},
			"servers.s.tools[1]",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := evaluate(t, parse(t, `{"servers": {"s": `+tt.server+`}}`), &policy.Call{Server: "s", Tool: "x"})
			assert.Equal(t, tt.place, place(&got))
			got.Rule = nil
			assert.Equal(t, tt.want, got)
		})
	}
}

// Every tool is a write unless a rule says read, or its server is trusted and its hint says so
// (D5).
// The first of the rule, the default of the server and the defaults that says hold_for wins.
func TestHoldFor(t *testing.T) {
	t.Parallel()
	d := parse(t, `{"defaults": {"hold_for": "40s"}, "servers": {
		"own": {"default": {"hold_for": "2m"}, "tools": [
			{"match": "rule", "hold_for": "5m"},
			{"match": "other", "when": {"path": "$.n", "op": ">", "value": 1}, "hold_for": "1h"}]},
		"plain": {"tools": [{"match": "x", "verdict": "deny"}]}}}`)
	for _, tt := range []struct {
		server, tool, args string
		want               time.Duration
	}{
		{"own", "rule", `{}`, 5 * time.Minute},
		{"own", "x", `{}`, 2 * time.Minute},
		{"own", "other", `{"n": 2}`, time.Hour},
		{"own", "other", `{}`, 2 * time.Minute}, // the rule may apply, and that changes no wait
		{"plain", "x", `{}`, 40 * time.Second},
		{"unknown", "x", `{}`, 40 * time.Second},
	} {
		got := evaluate(t, d, &policy.Call{Server: tt.server, Tool: tt.tool, Args: json.RawMessage(tt.args)})
		assert.Equal(t, tt.want, got.HoldFor, "%+v", tt)
	}
	assert.Zero(t, evaluate(t, parse(t, `{}`), &policy.Call{Server: "s", Tool: "x", Args: json.RawMessage(`{}`)}).HoldFor)
}

func TestEffect(t *testing.T) {
	t.Parallel()
	d := parse(t, `{"servers": {
		"trusted": {"trust_annotations": true, "tools": [{"match": "w", "effect": "write"}, {"match": "r", "effect": "read"}]},
		"plain": {"trust_annotations": false, "tools": [{"match": "r", "effect": "read"}, {"match": "x"}]}
	}}`)
	for _, tt := range []struct {
		server, tool string
		hint         bool
		want         journal.StepEffect
	}{
		{"trusted", "x", true, journal.StepEffectRead},
		{"trusted", "x", false, journal.StepEffectWrite},
		{"trusted", "w", true, journal.StepEffectWrite},
		{"trusted", "r", false, journal.StepEffectRead},
		{"plain", "x", true, journal.StepEffectWrite},
		{"plain", "r", false, journal.StepEffectRead},
		{"unknown", "x", true, journal.StepEffectWrite},
		{"sdk", "x", true, journal.StepEffectRead}, // the user's own code says it
		{"sdk", "x", false, journal.StepEffectWrite},
	} {
		got := evaluate(t, d, &policy.Call{Server: tt.server, Tool: tt.tool, ReadOnlyHint: tt.hint})
		assert.Equal(t, tt.want, got.Effect, "%+v", tt)
	}
}

func rule(fields string) string {
	return `{"servers": {"s": {"tools": [{"match": "x", ` + fields + `}]}}}`
}

func TestParseNamesThePlaceOfEachProblem(t *testing.T) {
	t.Parallel()
	const at = "servers.s.tools[0]."
	tests := []struct{ doc, place, message string }{
		{`{`, "", "is not JSON"},
		{`[]`, "", "must be an object"},
		{`null`, "", "must be an object"},
		{`{"version": 2}`, "version", "must be 1"},
		{`{"version": "1"}`, "version", "must be 1"},
		{`{"severs": {}}`, "severs", "unknown field; the fields here are defaults, servers, version"},
		{`{"Servers": {}}`, "Servers", "unknown field"},
		{`{"servers": {}, "servers": {}}`, "servers", "is there twice"},
		{`{"servers": null}`, "servers", "must be an object"},
		{`{"servers": {"": {}}}`, `servers[""]`, "needs a name"},
		{`{"defaults": {"verdict": "alow"}}`, "defaults.verdict", "must be one of allow, deny, require_approval"},
		{`{"defaults": {"verdict": null}}`, "defaults.verdict", "must be one of"},
		{`{"defaults": {"effect": "read"}}`, "defaults.effect", "only a rule can say that a tool is a read"},
		{`{"servers": {"s": {"default": "deny"}}}`, "servers.s.default", "must be an object"},
		{`{"servers": {"s": {"trust_annotations": "yes"}}}`, "servers.s.trust_annotations", "must be true or false"},
		{`{"servers": {"s": {"tools": {"match": "x"}}}}`, "servers.s.tools", "must be a list of rules"},
		{`{"servers": {"s": {"tools": [{"verdict": "deny"}]}}}`, "servers.s.tools[0]", "needs match"},
		{`{"servers": {"s": {"tools": [{"match": ""}]}}}`, at + "match", "empty pattern"},
		{`{"servers": {"s": {"tools": [{"match": "a||b"}]}}}`, at + "match", "empty pattern"},
		{`{"servers": {"s": {"tools": [{"match": "a | b"}]}}}`, at + "match", "a space"},
		{`{"servers": {"s": {"tools": [{"match": "get_[ab]"}]}}}`, at + "match", "do not support"},
		{`{"servers": {"s": {"tools": [{"match": null}]}}}`, at + "match", "must be a text"},
		{rule(`"verdict": "ask"`), at + "verdict", "must be one of"},
		{rule(`"verdict": "deny", "verdict": "allow"`), at + "verdict", "is there twice"},
		{rule(`"effect": "none"`), at + "effect", "must be one of read, write"},
		{rule(`"idempotent": "on"`), at + "idempotent", "must be true or false"},
		{rule(`"on_timeout": "require_approval"`), at + "on_timeout", "must be one of deny, allow"},
		{rule(`"gate_timeout": "30"`), at + "gate_timeout", "a duration such as"},
		{rule(`"gate_timeout": 30`), at + "gate_timeout", "a duration such as"},
		{rule(`"gate_timeout": "0s"`), at + "gate_timeout", "from 1s to 720h"},
		{rule(`"gate_timeout": "721h"`), at + "gate_timeout", "from 1s to 720h"},
		{rule(`"hold_for": 50`), at + "hold_for", "a duration such as"},
		{rule(`"hold_for": "500ms"`), at + "hold_for", "from 1s to 24h"},
		{rule(`"hold_for": "25h"`), at + "hold_for", "from 1s to 24h"},
		{rule(`"ignore_args": ["$.a", "b"]`), at + "ignore_args[1]", "is not an argument path"},
		{rule(`"ignore_args": []`), at + "ignore_args", "must not be empty"},
		{rule(`"ignore_args": "$.a"`), at + "ignore_args", "must be a list"},
		{rule(`"when": null`), at + "when", "must be an object"},
		{rule(`"when": {}`), at + "when", "needs path"},
		{rule(`"when": {"all": []}`), at + "when.all", "must not be empty"},
		{rule(`"when": {"any": []}`), at + "when.any", "must not be empty"},
		{rule(`"when": {"any": null}`), at + "when.any", "must be a list"},
		{rule(`"when": {"all": [{"path": "$.a", "op": "exists"}], "any": [{"path": "$.a", "op": "exists"}]}`), at + "when", "use one of them"},
		{rule(`"when": {"all": [{"path": "$.a", "op": "exists"}], "op": "exists"}`), at + "when.op", "unknown field"},
		{rule(`"when": {"all": [{"any": []}]}`), at + "when.all[0].any", "unknown field"},
		{rule(`"when": {"path": "$.force ", "op": "exists"}`), at + "when.path", `$["a key"]`},
		{rule(`"when": {"path": "$.a", "op": "=", "value": 1}`), at + "when.op", "must be one of ==, !=, >"},
		{rule(`"when": {"path": "a", "op": "==", "value": 1}`), at + "when.path", "is not an argument path"},
		{rule(`"when": {"path": "$.a", "op": "=="}`), at + "when", "needs value"},
		{rule(`"when": {"path": "$.a", "value": 1}`), at + "when", "needs op"},
		{rule(`"when": {"path": "$.a", "op": "==", "value": null}`), at + "when.value", "must be a string, a number, true or false"},
		{rule(`"when": {"path": "$.a", "op": "==", "value": [1]}`), at + "when.value", "must be a string, a number, true or false"},
		{rule(`"when": {"path": "$.a", "op": "==", "value": 1e2000}`), at + "when.value", "out of range"},
		{rule(`"when": {"path": "$.a", "op": ">", "value": "100"}`), at + "when.value", "must be a number"},
		{rule(`"when": {"path": "$.a", "op": "in", "value": "main"}`), at + "when.value", "must be a list"},
		{rule(`"when": {"path": "$.a", "op": "in", "value": []}`), at + "when.value", "must not be empty"},
		{rule(`"when": {"path": "$.a", "op": "not_in", "value": ["1", 1]}`), at + "when.value[1]", "the type of the first value"},
		{rule(`"when": {"path": "$.a", "op": "in", "value": [null]}`), at + "when.value[0]", "must be a string"},
		{rule(`"when": {"path": "$.a", "op": "matches", "value": "a?"}`), at + "when.value", "do not support"},
		{rule(`"when": {"path": "$.a", "op": "exists", "value": "no"}`), at + "when.value", "must be true or false"},
		{rule(`"when": {"path": "$.a", "op": "==", "value": "x\ud83c"}`), at + "when", "not valid Unicode"},
		{rule(`"when": {"all": [{"path": "$[\"\\ud83c\"]", "op": "exists"}]}`), at + "when.all[0]", "not valid Unicode"},
		{rule(`"undo": "never"`), at + "undo", "must be"},
		{rule(`"undo": null`), at + "undo", "must be"},
		{rule(`"undo": {}`), at + "undo", "must be"},
		{rule(`"undo": {"manual": ""}`), at + "undo.manual", "must not be empty"},
		{rule(`"undo": {"manual": "a", "tool": "b", "args": {}}`), at + "undo", "must be"},
		{rule(`"undo": {"manual": "a", "args": {}}`), at + "undo", "must be"},
		{rule(`"undo": {"tool": "close"}`), at + "undo", "needs args"},
		{rule(`"undo": {"tool": "close", "args": []}`), at + "undo.args", "must be an object"},
		{rule(`"undo": {"tool": "close", "args": {"a": 1, "a": 2}}`), at + "undo.args.a", "is there twice"},
		{rule(`"undo": {"tool": "close", "args": {"l": [1, {"b": {}, "c.d": [], "b": 1}], "b": 1}}`), at + "undo.args.l[1].b", "is there twice"},
		{rule(`"undo": {"tool": "close", "args": {}, "sever": "a"}`), at + "undo.sever", "unknown field"},
	}
	for _, tt := range tests {
		_, err := policy.Parse(json.RawMessage(tt.doc))
		var invalid *policy.InvalidError
		if !assert.ErrorAs(t, err, &invalid, tt.doc) {
			continue
		}
		require.ErrorIs(t, err, policy.ErrInvalid)
		assert.Equal(t, tt.place, invalid.Problems[0].Place, tt.doc)
		assert.Contains(t, invalid.Problems[0].Message, tt.message, tt.doc)
	}

	// One mistake is one problem.
	for _, doc := range []string{
		`{"servers": {"s": {"tools": [null]}}}`, rule(`"when": null`), rule(`"when": {"all": [1]}`),
		rule(`"when": {"path": "$.a", "op": "=", "value": 1}`), rule(`"when": {"path": "$.a", "op": "is", "value": "b"}`),
		rule(`"when": {"path": "$.a", "op": "contains", "value": [1, "a"]}`), rule(`"when": {"path": "$.a", "value": "b"}`),
		rule(`"when": {"path": "$.a", "op": "in", "value": [null, 1, 2]}`), rule(`"undo": {"tool": "close", "args": []}`),
	} {
		var invalid *policy.InvalidError
		_, err := policy.Parse(json.RawMessage(doc))
		if assert.ErrorAs(t, err, &invalid, doc) {
			assert.Len(t, invalid.Problems, 1, "%s: %v", doc, err)
		}
	}

	_, err := policy.Parse(json.RawMessage(`{"severs": {}, "defaults": {"verdict": "no"}}`))
	assert.EqualError(t, err, "invalid policy: severs: unknown field; the fields here are defaults, servers, version; "+
		"defaults.verdict: must be one of allow, deny, require_approval", "all the problems")
}

// The document of the design (4.1) is valid, and the undo of a rule stays as it is.
func TestTheDocumentOfTheDesign(t *testing.T) {
	t.Parallel()
	d := parse(t, `{
		"version": 1,
		"defaults": {"verdict": "allow", "effect": "write", "gate_timeout": "24h", "on_timeout": "deny"},
		"servers": {
			"github": {"default": {"verdict": "allow"}, "tools": [
				{"match": "get_*|list_*|search_*", "effect": "read"},
				{"match": "create_issue", "ignore_args": ["$.client_request_id"],
				 "undo": {"tool": "close_issue", "args": {"repo": "{{args.repo}}", "number": "{{result.number}}"}}},
				{"match": "merge_pull_request", "verdict": "require_approval", "gate_timeout": "30m", "undo": "irreversible",
				 "when": {"all": [{"path": "$.base", "op": "in", "value": ["main", "release"]}]}},
				{"match": "delete_*", "verdict": "deny", "undo": {"manual": "Restore it by hand"}}
			]},
			"payments": {"default": {"verdict": "require_approval"}, "tools": [
				{"match": "refund", "verdict": "require_approval", "on_timeout": "deny",
				 "when": {"any": [{"path": "$.amount", "op": ">", "value": 100}]}}
			]}
		}
	}`)
	got := evaluate(t, d, &policy.Call{Server: "github", Tool: "create_issue"})
	assert.JSONEq(t, `{"tool": "close_issue", "args": {"repo": "{{args.repo}}", "number": "{{result.number}}"}}`, string(got.Rule.Undo))
	got = evaluate(t, d, &policy.Call{Server: "github", Tool: "merge_pull_request"})
	assert.Equal(t, policy.VerdictRequireApproval, got.Verdict, "the call does not say its base")
}

// A stored document can be from another continua. A part of it that cannot be read fails the
// calls that need it, and no other call. It never lets a call skip a rule.
func TestAStoredDocumentWithAProblem(t *testing.T) {
	t.Parallel()
	for _, unreadable := range []string{``, `{`, `[]`, `{"version": 2}`, `{"severs": {}}`, `{"defaults": {"verdict": "ask"}}`} {
		_, err := policy.Load(json.RawMessage(unreadable))
		assert.ErrorIs(t, err, policy.ErrInvalid, unreadable)
	}

	d, err := policy.Load(json.RawMessage(`{"servers": {
		"s": {"tools": [
			{"match": "a", "verdict": "deny"},
			{"match": "b", "verdict": "ask"},
			{"match": "c", "when": null, "verdict": "deny"},
			{"match": "[", "verdict": "allow"},
			{"match": "*", "verdict": "allow"}
		]},
		"twice": {"tools": [{"match": "a", "match": "b", "verdict": "deny"}, {"match": "*"}]},
		"broken": {"default": {"verdict": "ask"}, "tools": [{"match": "a"}]}
	}}`))
	require.NoError(t, err)
	for _, tt := range []struct{ server, tool, problem string }{
		{"s", "a", ""},
		{"s", "b", "servers.s.tools[1].verdict"},
		{"s", "c", ""},
		{"s", "d", "servers.s.tools[3].match"},
		{"twice", "a", "servers.twice.tools[0].match: is there twice"},
		{"twice", "b", "servers.twice.tools[0].match: is there twice"},
		{"broken", "a", "servers.broken.default.verdict"},
		{"other", "a", ""},
	} {
		_, evaluated := d.Evaluate(&policy.Call{Server: tt.server, Tool: tt.tool, Args: json.RawMessage(`{}`)})
		_, found := d.Rule(tt.server, tt.tool)
		for _, err := range []error{evaluated, found} {
			if tt.problem == "" {
				assert.NoError(t, err, "%s %s", tt.server, tt.tool)
				continue
			}
			assert.ErrorIs(t, err, policy.ErrInvalid)
			assert.ErrorContains(t, err, tt.problem)
		}
	}
}

func TestWarnings(t *testing.T) {
	t.Parallel()
	const (
		noEffect     = policy.WarningNoEffect
		noUndo       = policy.WarningWriteWithoutUndo
		irreversible = policy.WarningIrreversibleAllowed
		pattern      = policy.WarningIdempotentPattern
	)
	const when = `"when": {"path": "$.a", "op": "exists"}`
	for _, tt := range []struct {
		doc string
		// want is the code and the place of each warning.
		want []string
	}{
		{`{}`, nil},
		{`{"defaults": {"verdict": "deny"}}`, nil},
		{`{"servers": {"s": {"default": {"verdict": "require_approval"}, "tools": [{"match": "x"}]}}}`, nil},
		{rule(`"verdict": "deny"`), nil},
		{rule(`"verdict": "require_approval", "undo": "irreversible"`), nil},
		{rule(`"effect": "read"`), nil},
		{rule(`"verdict": "allow"`), []string{noUndo + " servers.s.tools[0]"}},
		{rule(`"undo": {"manual": "a"}`), nil},
		{rule(`"effect": "read", "undo": "irreversible"`), []string{noEffect + " servers.s.tools[0].undo"}},
		{rule(`"undo": "irreversible"`), []string{irreversible + " servers.s.tools[0]"}},
		{rule(`"effect": "read", "ignore_args": ["$.a"]`), nil},
		{
			`{"servers": {"s": {"tools": [{"match": "*", "effect": "read"}, {"match": "x", "effect": "read", "ignore_args": ["$.a"]}]}}}`,
			[]string{noEffect + " servers.s.tools[1].ignore_args"},
		},
		{rule(`"effect": "read", "idempotent": true, ` + when), []string{noEffect + " servers.s.tools[0].idempotent"}},
		{`{"servers": {"sdk": {"tools": [{"match": "x", "effect": "read", "ignore_args": ["$.a"], "idempotent": true}]}}}`, nil},
		{`{"servers": {"s": {"trust_annotations": true, "tools": [{"match": "x"}, {"match": "y", "effect": "write"}]}}}`, []string{noUndo + " servers.s.tools[1]"}},
		{`{"servers": {"s": {"trust_annotations": true, "tools": [{"match": "x", "verdict": "allow", "undo": "irreversible"}]}}}`, []string{irreversible + " servers.s.tools[0]"}},
		{
			`{"servers": {"sdk": {"default": {"hold_for": "2m"}, "tools": [{"match": "x", "effect": "read", "hold_for": "1m"}]}}}`,
			[]string{noEffect + " servers.sdk.default.hold_for", noEffect + " servers.sdk.tools[0].hold_for"},
		},
		{rule(`"effect": "read", "hold_for": "2m"`), nil},
		// idempotent works at once.
		{`{"servers": {"s": {"trust_annotations": true, "tools": [{"match": "get|a*", "idempotent": true}]}}}`, []string{pattern + " servers.s.tools[0].idempotent"}},
		{`{"servers": {"s": {"trust_annotations": true, "tools": [{"match": "get|set", "idempotent": true}]}}}`, nil},
		{`{"servers": {"s": {"tools": [{"match": "*", "effect": "read", "idempotent": true}]}}}`, nil},
		// Only the first rule that names a tool gives idempotent and ignore_args.
		{
			`{"servers": {"sdk": {"tools": [
				{"match": "a*", "effect": "read", ` + when + `},
				{"match": "b|c", "effect": "read"},
				{"match": "ab*|b|a", "effect": "read", "idempotent": true, "ignore_args": ["$.a"]},
				{"match": "a|d", "effect": "read", "idempotent": true, "ignore_args": ["$.a"]},
				{"match": "b*", "effect": "read", "idempotent": true}
			]}}}`,
			[]string{noEffect + " servers.sdk.tools[2].ignore_args", noEffect + " servers.sdk.tools[2].idempotent"},
		},
		{rule(`"verdict": "ask"`), []string{policy.WarningInvalid + " servers.s.tools[0].verdict"}},
		{`[]`, []string{policy.WarningInvalid + " "}},
	} {
		warnings := policy.Warnings(json.RawMessage(tt.doc))
		got := make([]string, len(warnings))
		for i, w := range warnings {
			got[i] = w.Code + " " + w.Place
			assert.NotEmpty(t, w.Message)
		}
		assert.Equal(t, strings.Join(tt.want, "\n"), strings.Join(got, "\n"), tt.doc)
	}
}

func TestTheSizeOfADocument(t *testing.T) {
	t.Parallel()
	size := func(n int) json.RawMessage {
		const empty = `{"servers":{"":{}}}`
		return json.RawMessage(`{"servers":{"` + strings.Repeat("s", n-len(empty)) + `":{}}}`)
	}
	_, err := policy.Parse(size(policy.MaxDocumentBytes))
	require.NoError(t, err)
	_, err = policy.Parse(size(policy.MaxDocumentBytes + 1))
	require.ErrorIs(t, err, policy.ErrInvalid)
	assert.ErrorContains(t, err, "over the limit of 1 MiB")
}

// The search for rules that never apply stays short for the largest document.
func TestWarningsOfALargeDocument(t *testing.T) {
	t.Parallel()
	const rules = 20_000
	var doc strings.Builder
	doc.WriteString(`{"servers":{"s":{"tools":[`)
	for i := range rules {
		if i > 0 {
			doc.WriteByte(',')
		}
		fmt.Fprintf(&doc, `{"match":"*%d","idempotent":true}`, i)
	}
	doc.WriteString(`]}}}`)
	start := time.Now()
	assert.GreaterOrEqual(t, len(policy.Warnings(json.RawMessage(doc.String()))), rules)
	assert.Less(t, time.Since(start), 20*time.Second)
}
