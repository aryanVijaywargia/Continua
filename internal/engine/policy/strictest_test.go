package policy_test

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
)

// The wait of a call is the strictest one of the results that wait.
func TestTheWaitOfARuleThatMayApply(t *testing.T) {
	t.Parallel()
	const when = `"when": {"path": "$.v", "op": "<", "value": 10}`
	rule := func(verdict, timeout, onTimeout string) string {
		return fmt.Sprintf(`{"match": "x", "verdict": %q, "gate_timeout": %q, "on_timeout": %q, %s}`, verdict, timeout, onTimeout, when)
	}
	const approve, allow, deny = "require_approval", "allow", "deny"
	for _, tt := range []struct {
		name, otherwise string
		rules           []string
		want            string
	}{
		{"a short wait that allows", `"require_approval", "gate_timeout": "24h", "on_timeout": "allow"`, []string{rule(approve, "1s", allow)}, "require_approval 24h0m0s allow"},
		{"a long wait that allows", `"require_approval", "gate_timeout": "1s", "on_timeout": "allow"`, []string{rule(approve, "24h", allow)}, "require_approval 24h0m0s allow"},
		{"waits that deny", `"require_approval", "gate_timeout": "24h"`, []string{rule(approve, "1s", deny)}, "require_approval 1s deny"},
		{
			"a short wait that allows does not end a longer one that denies", `"require_approval", "gate_timeout": "24h", "on_timeout": "deny"`,
			[]string{rule(approve, "1s", allow)}, "require_approval 24h0m0s deny",
		},
		{
			"the shortest of the waits that deny", `"require_approval", "gate_timeout": "3h", "on_timeout": "deny"`,
			[]string{rule(approve, "1h", allow), rule(approve, "2h", deny)}, "require_approval 2h0m0s deny",
		},
		{
			"the longest wait before one that denies does not count", `"require_approval", "gate_timeout": "2h", "on_timeout": "deny"`,
			[]string{rule(approve, "48h", allow), rule(approve, "3h", allow)}, "require_approval 2h0m0s deny",
		},
		{"an allow has no wait", `"allow", "gate_timeout": "48h", "on_timeout": "deny"`, []string{rule(approve, "1h", allow)}, "require_approval 1h0m0s allow"},
		{"a deny has no wait", `"require_approval", "gate_timeout": "1h", "on_timeout": "allow"`, []string{rule(deny, "2h", allow)}, "deny 0s "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := parse(t, `{"servers": {"s": {"default": {"verdict": `+tt.otherwise+`}, "tools": [`+strings.Join(tt.rules, ",")+`]}}}`)
			for _, args := range []string{`{}`, `{"v": "100000"}`} {
				got := evaluate(t, d, &policy.Call{Server: "s", Tool: "x", Args: json.RawMessage(args)})
				assert.Equal(t, tt.want, fmt.Sprint(got.Verdict, " ", got.GateTimeout, " ", got.OnTimeout), args)
			}
		})
	}
}

// modelRule is a rule of the model. applies is what its when gives: holds, fails or unknown.
type modelRule struct {
	verdict, effect, onTimeout string
	timeout                    time.Duration
	applies                    string
}

func randomRule(r *rand.Rand) modelRule {
	one := func(of ...string) string { return of[r.IntN(len(of))] }
	return modelRule{
		verdict: one("allow", "deny", "require_approval", "require_approval", "require_approval"), effect: one("read", "write"),
		onTimeout: one("allow", "allow", "deny"), timeout: time.Duration(1+r.IntN(9)) * time.Minute, applies: one(holds, fails, unknown, unknown, unknown),
	}
}

func (m *modelRule) json() string {
	when := map[string]string{
		holds: `{"path": "$.a", "op": "==", "value": 1}`, fails: `{"path": "$.a", "op": "!=", "value": 1}`, unknown: `{"path": "$.b", "op": "!=", "value": 1}`,
	}
	return fmt.Sprintf(`{"match": "x", "verdict": %q, "effect": %q, "gate_timeout": %q, "on_timeout": %q, "when": %s}`,
		m.verdict, m.effect, m.timeout, m.onTimeout, when[m.applies])
}

// runs reports whether a call with this result may run at the time, when a person approved it
// at approved, or never for a negative one.
func (m *modelRule) runs(at, approved time.Duration) bool {
	inTime := approved >= 0 && approved <= at && approved < m.timeout
	return m.verdict == "allow" || m.verdict == "require_approval" && (inTime || m.onTimeout == "allow" && at >= m.timeout)
}

// The model tries each way in which the comparisons that cannot be evaluated could turn out,
// with first match wins and no third value. The decision must allow nothing that one of these
// results does not allow.
func TestTheDecisionIsTheStrictestOfAllTheResults(t *testing.T) {
	t.Parallel()
	const documents = 5000
	r := rand.New(rand.NewPCG(594, 765))
	for range documents {
		otherwise := randomRule(r)
		rules := make([]modelRule, r.IntN(5))
		texts := make([]string, len(rules))
		for i := range rules {
			rules[i] = randomRule(r)
			texts[i] = rules[i].json()
		}
		doc := fmt.Sprintf(`{"servers": {"s": {"trust_annotations": %t, "default": {"verdict": %q, "gate_timeout": %q, "on_timeout": %q}, "tools": [%s]}}}`,
			otherwise.effect == "read", otherwise.verdict, otherwise.timeout, otherwise.onTimeout, strings.Join(texts, ","))
		decision := evaluate(t, parse(t, doc), &policy.Call{Server: "s", Tool: "x", Args: json.RawMessage(`{"a": 1}`), ReadOnlyHint: true})
		got := modelRule{
			verdict: string(decision.Verdict), effect: string(decision.Effect), onTimeout: string(decision.OnTimeout), timeout: decision.GateTimeout,
		}

		results := make([]modelRule, 1<<len(rules))
		for world := range results {
			result := otherwise
			for i, rule := range rules {
				if rule.applies == holds || rule.applies == unknown && world&(1<<i) != 0 {
					result = rule
					break
				}
			}
			results[world] = result
		}
		has := func(is func(modelRule) bool) bool { return slices.ContainsFunc(results, is) }

		want := modelRule{verdict: "allow", effect: "read"}
		if has(func(m modelRule) bool { return m.effect == "write" }) {
			want.effect = "write"
		}
		switch {
		case has(func(m modelRule) bool { return m.verdict == "deny" }):
			want.verdict = "deny"
		case has(func(m modelRule) bool { return m.verdict == "require_approval" }):
			want.verdict, want.onTimeout = "require_approval", string(journal.GateTimeoutAllow)
			waiting := slices.DeleteFunc(slices.Clone(results), func(m modelRule) bool { return m.verdict != "require_approval" })
			slices.SortFunc(waiting, func(a, b modelRule) int { return int(a.timeout - b.timeout) })
			want.timeout = waiting[len(waiting)-1].timeout
			if first := slices.IndexFunc(waiting, func(m modelRule) bool { return m.onTimeout == "deny" }); first >= 0 {
				want.onTimeout, want.timeout = "deny", waiting[first].timeout
			}
		}
		if !assert.Equal(t, want, got, doc) {
			return
		}
		for at := time.Duration(0); at <= 10*time.Minute; at += time.Minute {
			for approved := -time.Minute; approved <= at; approved += time.Minute {
				if got.runs(at, approved) && has(func(m modelRule) bool { return !m.runs(at, approved) }) {
					t.Fatalf("the decision %+v lets a call run at %s, approved at %s, and a possible result does not: %s", got, at, approved, doc)
				}
			}
		}
	}
}
