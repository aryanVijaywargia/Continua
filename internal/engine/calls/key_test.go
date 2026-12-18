package calls

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/journal"
)

func TestWriteCanonical(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, in, want string }{
		{"keys sort and spaces go", `{ "b": 1, "a": [true, null, "x"] }`, `{"a":[true,null,"x"],"b":1}`},
		{"keys sort by UTF-16 code units", `{"דּ":1,"😀":2,"a":3}`, "{\"a\":3,\"\U0001F600\":2,\"דּ\":1}"},
		{"numbers as ECMAScript writes them", `[1.0,2e0,1e21,1e-7,0.000001,-0,-1.50,1E400]`, `[1,2,1e+21,1e-7,0.000001,0,-1.5,1E400]`},
		{"integers that a double holds", `[9007199254740992,123456789012345680000]`, `[9007199254740992,123456789012345680000]`},
		{"integers that a double cannot hold", `[9007199254740993,12345678901234567891]`, `[9007199254740993,12345678901234567891]`},
		{"strings", `"é \n\u001f\/\"\\<"`, "\"é \\n\\u001f/\\\"\\\\<\""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			decoder := json.NewDecoder(bytes.NewReader([]byte(tt.in)))
			decoder.UseNumber()
			var v any
			require.NoError(t, decoder.Decode(&v))
			var got bytes.Buffer
			writeCanonical(&got, v)
			assert.Equal(t, tt.want, got.String())
		})
	}
}

func TestHashArgs(t *testing.T) {
	t.Parallel()
	hash := func(args string) string {
		h, err := hashArgs(json.RawMessage(args), nil)
		require.NoError(t, err)
		return h
	}
	// The SHA-256 of {}.
	const none = "44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a"
	assert.Equal(t, none, hash(`{}`))
	assert.Equal(t, none, hash(`null`))
	assert.Equal(t, hash(`{"path":"/tmp/x","n":2.0}`), hash(`{ "n": 2, "path": "/tmp/x" }`))
	assert.NotEqual(t, hash(`{"id":9007199254740992}`), hash(`{"id":9007199254740993}`))
}

func TestCallKey(t *testing.T) {
	t.Parallel()
	server, tool, name := "github", "merge", "charge#card"
	const argsHash = "0123456789abcdef0123456789abcdef"
	tests := []struct {
		call Call
		want string
	}{
		{Call{Kind: journal.StepKindMCP, Server: &server, Tool: &tool}, "github/merge:0123456789abcdef"},
		{Call{Kind: journal.StepKindTool, Tool: &tool}, "merge:0123456789abcdef"},
		{Call{Kind: journal.StepKindModel}, "model:0123456789abcdef"},
		{Call{Kind: journal.StepKindStep, StepName: &name}, "charge#card"},
		{Call{Kind: journal.StepKindTool, Tool: &tool, StepName: &name}, "charge#card"},
	}
	for _, tt := range tests {
		assert.Equal(t, tt.want, tt.call.callKey(argsHash))
	}
}

func TestTraceContextParent(t *testing.T) {
	t.Parallel()
	const trace, span = "4bf92f3577b34da6a3ce929d0e0e4736", "00f067aa0ba902b7"
	tests := []struct {
		name, traceparent string
		valid             bool
	}{
		{"sampled", "00-" + trace + "-" + span + "-01", true},
		{"a later version has more fields", "01-" + trace + "-" + span + "-01-what", true},
		{"this version has no more fields", "00-" + trace + "-" + span + "-01-what", false},
		{"version ff", "ff-" + trace + "-" + span + "-01", false},
		{"no trace", "00-00000000000000000000000000000000-" + span + "-01", false},
		{"no span", "00-" + trace + "-0000000000000000-01", false},
		{"uppercase", "00-4BF92F3577B34DA6A3CE929D0E0E4736-" + span + "-01", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			traceID, spanID := (&TraceContext{Traceparent: tt.traceparent}).parent()
			if !tt.valid {
				assert.Nil(t, traceID)
				assert.Nil(t, spanID)
				return
			}
			assert.Equal(t, trace, *traceID)
			assert.Equal(t, span, *spanID)
		})
	}
}

func TestTraceContextRunID(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	tests := []struct {
		name, baggage string
		valid         bool
	}{
		{"alone", "continua.run=" + id.String(), true},
		{"among others, with a property", "tenant=a, continua.run = " + id.String() + " ;ttl=1,b=2", true},
		{"not an id", "continua.run=latest", false},
		{"another key", "x.continua.run=" + id.String(), false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := (&TraceContext{Baggage: tt.baggage}).RunID()
			assert.Equal(t, tt.valid, ok)
			if tt.valid {
				assert.Equal(t, id, got)
			}
		})
	}
}

func TestIgnoredArgs(t *testing.T) {
	t.Parallel()
	const args = `{"a": {"b": 1, "c": [1, {"d": 2}]}, "e": 3}`
	tests := []struct{ path, want string }{
		{"$.e", `{"a": {"b": 1, "c": [1, {"d": 2}]}}`},
		{"$.a.b", `{"a": {"c": [1, {"d": 2}]}, "e": 3}`},
		{"$.a.c[0]", `{"a": {"b": 1, "c": [null, {"d": 2}]}, "e": 3}`},
		{"$.a.c[1].d", `{"a": {"b": 1, "c": [1, {}]}, "e": 3}`},
		{"$.a.c[9]", args},
		{"$.x.y", args},
		{"$.e.f", args},
		{"$[0]", args},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			t.Parallel()
			p, err := parseArgPath(tt.path)
			require.NoError(t, err)
			got, err := hashArgs(json.RawMessage(args), []argPath{p})
			require.NoError(t, err)
			want, err := hashArgs(json.RawMessage(tt.want), nil)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
	for _, invalid := range []string{"", "$", "a", "$.", "$..a", "$a", "$[]", "$[-1]", "$[x]", "$[1", "$.a[1]b"} {
		_, err := parseArgPath(invalid)
		assert.ErrorIs(t, err, ErrInvalidPolicy, invalid)
	}
}

func TestMatchTool(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		match, tool string
		want        bool
	}{
		{"merge", "merge", true},
		{"merge", "merge_pr", false},
		{"get_*|list_*", "list_issues", true},
		{"get_*|list_*", "create_issue", false},
		{"*", "anything", true},
	} {
		got, err := matchTool(tt.match, tt.tool)
		require.NoError(t, err)
		assert.Equal(t, tt.want, got, "%s %s", tt.match, tt.tool)
	}
	_, err := matchTool("[", "x")
	assert.ErrorIs(t, err, ErrInvalidPolicy)
}
