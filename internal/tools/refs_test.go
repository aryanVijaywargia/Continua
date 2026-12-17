package tools

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An engine run names its trace, and is no entity without it.
func TestRefsOfRuns(t *testing.T) {
	t.Parallel()
	tool := &Tool{Entities: []Entity{{Kind: "run", Path: []string{"runs", "*"}}}}
	refs, err := tool.Refs(json.RawMessage(`{"runs": [{"id": "r1", "trace_id": "t1", "name": "order", "status": "open"}, {"id": "r2"}]}`))
	require.NoError(t, err)
	assert.Equal(t, []Ref{{Kind: "run", TraceID: "t1", ID: "r1", Name: "order", Status: "open"}}, refs)
}

// Refs returns the entities of a result once each, with the engine run of a trace and
// the spans of its events, and takes none from a payload.
func TestRefs(t *testing.T) {
	t.Parallel()
	tool := &Tool{Entities: []Entity{
		{Kind: "trace"},
		{Kind: "span", Path: []string{"spans", "*"}},
		{Kind: "session", Path: []string{"session"}},
	}}
	refs, err := tool.Refs(json.RawMessage(`{
		"id": "t1", "name": "checkout", "status": "failed", "run_id": "r2",
		"engine": {"run_id": "r1", "definition_name": "order", "status": "failed"},
		"session": {"id": "ses1", "name": "` + strings.Repeat("é", 200) + `"},
		"spans": [{"trace_id": "t1", "span_id": "s1", "name": "llm", "status": "completed"}, {"trace_id": "t1"}],
		"events": [
			{"trace_id": "t1", "span_id": "s1", "span_name": "llm"},
			{"trace_id": "t1", "span_id": "s2", "span_name": "tool"}
		],
		"input": {"untrusted": true, "source": "trace.input", "text": {"trace_id": "t9", "span_id": "s9"}}
	}`))
	require.NoError(t, err)
	assert.Equal(t, []Ref{
		{Kind: "trace", ID: "t1", Name: "checkout", Status: "failed"},
		{Kind: "run", TraceID: "t1", ID: "r1", Name: "order", Status: "failed"},
		{Kind: "run", TraceID: "t1", ID: "r2", Name: "checkout"},
		{Kind: "span", TraceID: "t1", ID: "s1", Name: "llm", Status: "completed"},
		{Kind: "session", ID: "ses1", Name: strings.Repeat("é", 60) + "…"},
		{Kind: "span", TraceID: "t1", ID: "s2", Name: "tool"},
	}, refs)
}

func TestRefURL(t *testing.T) {
	t.Parallel()
	project := "?project_id=" + projectID.String()
	for want, ref := range map[string]Ref{
		"/traces/t1" + project:                        {Kind: "trace", ID: "t1"},
		"/traces/t1" + project + "&span=s%2F1":        {Kind: "span", TraceID: "t1", ID: "s/1"},
		"/sessions/ses1" + project:                    {Kind: "session", ID: "ses1"},
		"/engine/runs" + project + "&run=r1&trace=t2": {Kind: "run", TraceID: "t2", ID: "r1"},
	} {
		assert.Equal(t, want, ref.URL(projectID))
	}
}
