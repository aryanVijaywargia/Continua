package api

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/policy"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// The policy is stored, read back as it was sent, and used by the test endpoint. The response
// of the store says that a verdict is not enforced.
func TestPolicyEndpoints(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "continua.db")
	_, router := newEngineServer(t, path)

	rec := call(router, http.MethodGet, "/v1/policy", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	builtIn := decodeJSONBody[Policy](t, rec)
	assert.Zero(t, builtIn.Version)
	assert.Nil(t, builtIn.CreatedAt)
	assert.Empty(t, *builtIn.Warnings)
	const refund = `{"server": "payments", "tool": "refund", "args": {"id": 9007199254740993}, "read_only_hint": true}`
	rec = call(router, http.MethodPost, "/v1/policy:test", refund)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"verdict": "allow", "effect": "write", "policy_version": 0}`, rec.Body.String())
	versions, err := sqlite.SchemaVersions(context.Background(), path)
	require.NoError(t, err)
	assert.NotContains(t, versions, "engine", "a read creates no engine table")

	const doc = `{"version":1,"servers":{"payments":{"trust_annotations":true,"tools":[` +
		`{"match":"refund","verdict":"require_approval","undo":{"manual":"Ask 9007199254740993"},"when":{"path":"$.id","op":"==","value":9007199254740993}}]}}}`
	rec = call(router, http.MethodPut, "/v1/policy", `{"base_version": 0, "doc": `+doc+`}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), doc, "the document as it was sent")
	stored := decodeJSONBody[Policy](t, rec)
	assert.Equal(t, int64(1), stored.Version)
	assert.WithinDuration(t, time.Now(), *stored.CreatedAt, time.Minute)
	require.Len(t, *stored.Warnings, 1)
	warning := (*stored.Warnings)[0]
	assert.Equal(t, "verdict_not_enforced", warning.Code)
	assert.Equal(t, "servers.payments.tools[0].verdict", *warning.Rule)
	assert.Contains(t, warning.Message, "does not enforce it yet")

	assert.Equal(t, stored, decodeJSONBody[Policy](t, call(router, http.MethodGet, "/v1/policy", "")))

	rec = call(router, http.MethodPost, "/v1/policy:test", refund)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"verdict": "require_approval", "effect": "read", "policy_version": 1, "rule": "servers.payments.tools[0]",
		"gate_timeout": "24h", "on_timeout": "deny",
		"undo": {"manual": "Ask 9007199254740993"}}`, rec.Body.String())
	rec = call(router, http.MethodPost, "/v1/policy:test", `{"server": "payments", "tool": "refund", "args": {"id": 9007199254740992}}`)
	assert.JSONEq(t, `{"verdict": "allow", "effect": "write", "policy_version": 1}`, rec.Body.String())
}

func TestPolicyRequestsThatAreRefused(t *testing.T) {
	t.Parallel()
	_, router := newEngineServer(t, filepath.Join(t.TempDir(), "continua.db"))
	require.Equal(t, http.StatusOK, call(router, http.MethodPut, "/v1/policy", `{"base_version": 0, "doc": {}}`).Code)
	for _, tt := range []struct {
		name, method, path, body string
		status                   int
		code, message            string
	}{
		{"a stale base", http.MethodPut, "/v1/policy", `{"base_version": 0, "doc": {"version": 1}}`, http.StatusConflict, "policy_changed", "version 1 is active"},
		{"no base", http.MethodPut, "/v1/policy", `{"doc": {}}`, http.StatusBadRequest, "invalid_request", "base_version"},
		{"no document", http.MethodPut, "/v1/policy", `{"base_version": 1}`, http.StatusBadRequest, "invalid_request", "doc"},
		{"a null document", http.MethodPut, "/v1/policy", `{"base_version": 1, "doc": null}`, http.StatusBadRequest, "invalid_policy", "must be an object"},
		{
			"a typo", http.MethodPut, "/v1/policy", `{"base_version": 1, "doc": {"servers": {"s": {"tools": [{"match": "x", "verdct": "deny"}]}}}}`,
			http.StatusBadRequest, "invalid_policy", "servers.s.tools[0].verdct: unknown field",
		},
		{
			"a bad undo template", http.MethodPut, "/v1/policy",
			`{"base_version": 1, "doc": {"servers": {"s": {"tools": [{"match": "x", "undo": {"tool": "y", "args": {"id": "{{ result.id }}"}}}]}}}}`,
			http.StatusBadRequest, "invalid_policy", "servers.s.tools[0].undo.args.id: ",
		},
		{
			"a document that is too large", http.MethodPut, "/v1/policy", `{"base_version": 1, "doc": {"servers": {"` + strings.Repeat("s", policy.MaxDocumentBytes) + `": {}}}}`,
			http.StatusBadRequest, "invalid_policy", "over the limit of 1 MiB",
		},
		{"no arguments", http.MethodPost, "/v1/policy:test", `{"server": "s", "tool": "x"}`, http.StatusBadRequest, "invalid_request", "args"},
		{"no server", http.MethodPost, "/v1/policy:test", `{"tool": "x", "args": {}}`, http.StatusBadRequest, "invalid_request", "server"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := call(router, tt.method, tt.path, tt.body)
			assert.Equal(t, tt.status, rec.Code)
			got := decodeJSONBody[Error](t, rec)
			assert.Equal(t, tt.code, got.Code)
			assert.Contains(t, got.Message, tt.message)
		})
	}
	assert.Equal(t, int64(1), decodeJSONBody[Policy](t, call(router, http.MethodGet, "/v1/policy", "")).Version, "nothing was stored")
}

// The console shows each problem at its place, so the answer has them apart from the message.
func TestARefusedPolicyListsItsProblems(t *testing.T) {
	t.Parallel()
	_, router := newEngineServer(t, filepath.Join(t.TempDir(), "continua.db"))
	rec := call(router, http.MethodPut, "/v1/policy", `{"base_version": 0, "doc": {"version": 2, "servers": {"a; b": {"tools": [{"verdict": "deny"}]}}}}`)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	got := decodeJSONBody[PolicyError](t, rec)
	require.NotNil(t, got.Detail)
	assert.Equal(t, []PolicyProblem{
		{Place: "version", Message: "must be 1, the only version of the format"},
		{Place: `servers["a; b"].tools[0]`, Message: "needs match, the names of its tools"},
	}, got.Detail.Problems)
}

// The console finds a place in its own text, so it writes the names as the server does. Its test
// in web/src/utils/rawJson.test.ts has the same names.
func TestThePlacesOfNames(t *testing.T) {
	t.Parallel()
	_, router := newEngineServer(t, filepath.Join(t.TempDir(), "continua.db"))
	for name, want := range map[string]string{
		`a\"b`:                  `a\"b`,
		`a\\b`:                  `a\\b`,
		`a\u0007\u000b\n\u0001`: `a\a\v\n\x01`,
		"a\x7f\u0080b":          `a\x7f\u0080b`,
		"my\u00a0server":        `my\u00a0server`,
		"a\u200bb":              `a\u200bb`,
		"é 😀 <&>":               "é 😀 <&>",
		"\U000e0001":            `\U000e0001`,
		`\ud800`:                "\ufffd",
		"q.tools[0]":            "q.tools[0]",
	} {
		rec := call(router, http.MethodPut, "/v1/policy", `{"base_version": 0, "doc": {"servers": {"`+name+`": 1}}}`)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Equal(t, `servers["`+want+`"]`, decodeJSONBody[PolicyError](t, rec).Detail.Problems[0].Place)
	}
}

// A client shows the document to its user, so it comes back with the characters that were sent.
func TestAPolicyKeepsItsCharacters(t *testing.T) {
	t.Parallel()
	_, router := newEngineServer(t, filepath.Join(t.TempDir(), "continua.db"))
	const doc = `{"servers":{"a&b":{"tools":[{"match":"pay","when":{"path":"$.amount","op":">=","value":1},"undo":{"manual":"<b>\u003e\u2028` + "\u2028" + `"}}]}}}`
	rec := call(router, http.MethodPut, "/v1/policy", `{"base_version": 0, "doc": `+doc+`}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), doc)
	assert.Contains(t, call(router, http.MethodGet, "/v1/policy", "").Body.String(), doc)
	rec = call(router, http.MethodPost, "/v1/policy:test", `{"server": "a&b", "tool": "pay", "args": {"amount": 2}}`)
	assert.Contains(t, rec.Body.String(), `{"manual":"<b>\u003e\u2028`+"\u2028"+`"}`)
}

// The example that the policy page of the console inserts is a policy that the server takes.
func TestTheExampleOfThePolicyPage(t *testing.T) {
	t.Parallel()
	example, err := os.ReadFile("../../web/src/pages/policy/examplePolicy.json")
	require.NoError(t, err)
	_, router := newEngineServer(t, filepath.Join(t.TempDir(), "continua.db"))
	rec := call(router, http.MethodPut, "/v1/policy", `{"base_version": 0, "doc": `+string(example)+`}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	for _, w := range *decodeJSONBody[Policy](t, rec).Warnings {
		assert.Equal(t, policy.WarningVerdictNotEnforced, w.Code, w.Message)
	}
	rec = call(router, http.MethodPost, "/v1/policy:test", `{"server": "github", "tool": "merge_pull_request", "args": {"base": "main"}}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, PolicyVerdictRequireApproval, decodeJSONBody[PolicyTestResponse](t, rec).Verdict)
}

// A completed write shows how to undo it, in the answer of the completion and in the run.
func TestTheUndoOfAStep(t *testing.T) {
	t.Parallel()
	f := newCallsFixture(t)
	require.Equal(t, http.StatusOK, call(f.router, http.MethodPut, "/v1/policy", `{"base_version": 0, "doc": {"servers": {"github": {"tools": [
		{"match": "merge", "undo": {"tool": "revert", "args": {"pr": "{{args.pr}}", "sha": "{{result.sha}}"}, "idempotent": true}}]}}}}`).Code)
	run := postOK[Run](t, f, "/v1/runs", `{"origin":"gateway","name":"agent"}`)
	runPath := "/v1/runs/" + run.Id.String()
	postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c1", `{"pr":9007199254740993}`))
	step := postOK[RunStep](t, f, runPath+"/calls/1:complete", `{"client_call_id":"c1","result":{"content":[{"type":"text","text":"{\"sha\":\"abc\"}"}]}}`)
	assert.Equal(t, UndoStateAvailable, step.UndoState)

	rec := call(f.router, http.MethodGet, runPath, "")
	assert.Contains(t, rec.Body.String(), `"value":{"pr":9007199254740993,"sha":"abc"}`)
	assert.Equal(t, step, decodeJSONBody[RunDetail](t, rec).Steps[0])
	require.NotNil(t, step.UndoSpec)
	require.NotNil(t, step.UndoSpec.Args)
	step.UndoSpec.Args = nil
	server, tool, rule := "github", "revert", "servers.github.tools[0]"
	assert.Equal(t, UndoSpec{Server: &server, Tool: &tool, Idempotent: true, PolicyVersion: 1, PolicyRule: &rule}, *step.UndoSpec)

	postOK[CallBeginResponse](t, f, runPath+"/calls:begin", beginBody("c2", `{"pr":2}`))
	step = postOK[RunStep](t, f, runPath+"/calls/2:complete", `{"client_call_id":"c2","result":{"content":[]}}`)
	assert.Equal(t, UndoStateManual, step.UndoState)
	assert.Contains(t, *step.UndoSpec.Reason, "{{result.sha}}")
	assert.Nil(t, step.UndoSpec.Args)
}

// A stored document that this server cannot read, such as one of a newer continua, is shown
// with its problems, fails the evaluation, and can be replaced.
func TestAStoredPolicyThatCannotBeRead(t *testing.T) {
	t.Parallel()
	server, router := newEngineServer(t, filepath.Join(t.TempDir(), "continua.db"))
	const doc = `{"version":2,"servers":{}}`
	require.NoError(t, server.engine.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.PutPolicy(ctx, json.RawMessage(doc))
		return err
	}))
	rec := call(router, http.MethodGet, "/v1/policy", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), doc)
	warnings := *decodeJSONBody[Policy](t, rec).Warnings
	require.Len(t, warnings, 1)
	assert.Equal(t, "invalid_policy", warnings[0].Code)
	assert.Equal(t, "version", *warnings[0].Rule)

	rec = call(router, http.MethodPost, "/v1/policy:test", `{"server": "s", "tool": "x", "args": {}}`)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "invalid_policy", decodeJSONBody[Error](t, rec).Code)
	assert.Equal(t, http.StatusOK, call(router, http.MethodPut, "/v1/policy", `{"base_version": 1, "doc": {}}`).Code)
}

func TestShortDuration(t *testing.T) {
	t.Parallel()
	for duration, want := range map[time.Duration]string{
		24 * time.Hour: "24h", 90 * time.Minute: "1h30m", 30 * time.Minute: "30m", 10 * time.Second: "10s", time.Hour + 10*time.Second: "1h0m10s",
		20*time.Minute + 1500*time.Millisecond: "20m1.5s",
	} {
		assert.Equal(t, want, shortDuration(duration))
	}
}
