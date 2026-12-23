package tools_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/api"
	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
	"github.com/continua-ai/continua/internal/tools"
)

// OnlyTraces holds for each tool that looks through the project, whatever the call asks
// for, and only narrows what it asks for.
func TestOnlyTraces(t *testing.T) {
	s, exec := testutil.NewStoreAndExec(t)
	project := testutil.CreateProject(t, s)
	seed := func(name, status string, start time.Time, engine bool) uuid.UUID {
		trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: project.ID, TraceID: name, Name: &name, Status: status, StartTime: &start,
		})
		testutil.UpsertSpan(t, s, &store.UpsertSpanParams{
			ProjectID: project.ID, TraceID: trace.ID, SpanID: "s-" + name, Name: "charge " + name, Type: "tool",
			// The span has neither the status nor the time of its trace.
			Status: "completed", Level: "default", StartTime: t0.Add(-time.Hour),
		})
		if engine {
			exec(`UPDATE traces SET engine_run_id = $1, engine_projection_state = 'up_to_date' WHERE id = $2`, uuid.New(), trace.ID)
		}
		return trace.ID
	}
	seed("old", "failed", t0.Add(-24*time.Hour), true)
	okID := seed("ok", "completed", t0, true)
	seed("plain", "failed", t0, false)
	seed("wanted", "failed", t0.Add(time.Minute), true)

	router := api.NewInProcessRouter(api.NewServer(s, nil), middleware.NewLocalProjectResolver(s))
	dispatcher := tools.NewDispatcher(router, tools.OnlyTraces(tools.TraceFilter{StartTimeFrom: t0.In(time.FixedZone("", 19800)), Status: "failed", EngineOnly: true}))
	call := func(name, args string) (map[string]any, error) {
		raw, err := dispatcher.Call(context.Background(), project.ID, name, json.RawMessage(args))
		var result map[string]any
		if err == nil {
			require.NoError(t, json.Unmarshal(raw, &result))
		}
		return result, err
	}
	const span = `"start_time_from":"2020-01-01T00:00:00Z","start_time_to":"2030-01-01T00:00:00Z","measures":["count"]`
	for _, tt := range []struct {
		tool, args string
		want       []string
	}{
		{"list_traces", `{}`, []string{"wanted"}},
		{"list_traces", `{"start_time_from":"2020-01-01T00:00:00Z","status":"failed","engine_only":false}`, []string{"wanted"}},
		{"list_traces", `{"start_time_from":"2026-12-01T10:00:00Z"}`, nil},
		{"search_traces", `{}`, []string{"wanted"}},
		{"search_traces", `{"filters":[{"field":"start_time","op":"gte","value":"2020-01-01T00:00:00Z"}]}`, []string{"wanted"}},
		{"search_traces", `{"filters":[{"field":"status","op":"eq","value":"completed"}]}`, nil},
		{"search_spans", `{"query":"charge"}`, []string{"charge wanted"}},
		{"search_spans", `{"query":"charge","filters":[{"field":"trace_status","op":"eq","value":"completed"}]}`, nil},
		{"aggregate", `{"entity":"traces","group_by":["name"],` + span + `}`, []string{"wanted"}},
		{"aggregate", `{"entity":"spans","group_by":["name"],` + span + `}`, []string{"charge wanted"}},
		{"aggregate", `{"entity":"spans","group_by":["name"],"filters":null,` + span + `}`, []string{"charge wanted"}},
	} {
		t.Run(tt.tool+" "+tt.args, func(t *testing.T) {
			result, err := call(tt.tool, tt.args)
			require.NoError(t, err)
			var names []string
			for _, list := range []string{"traces", "spans", "groups"} {
				rows, _ := result[list].([]any)
				for _, row := range rows {
					names = append(names, fmt.Sprint(row.(map[string]any)["name"]))
				}
			}
			assert.Equal(t, tt.want, names)
		})
	}

	for _, args := range []string{`{"status":"completed"}`, `{"status":["failed","completed"]}`, `{"start_time_from":"yesterday"}`} {
		_, err := call("list_traces", args)
		require.ErrorIs(t, err, tools.ErrInvalidArguments, args)
	}

	// A trace that the user or an earlier answer names can be read.
	result, err := call("get_trace", fmt.Sprintf(`{"id":%q}`, okID))
	require.NoError(t, err)
	assert.Equal(t, okID.String(), result["id"])
}

// OnlyTraces holds for list_runs too: a run passes when its trace would. Its trace starts
// when the run is created, and runs while the run has not ended.
func TestOnlyTracesNarrowsRuns(t *testing.T) {
	s, exec := testutil.NewStoreAndExec(t)
	runs := testutil.Journal(s)
	if runs == nil {
		t.Skip("Postgres has no engine runs")
	}
	project := testutil.CreateProject(t, s)
	seed := func(name string, status journal.RunStatus, created time.Time) {
		trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: project.ID, TraceID: name, StartTime: &created})
		run := testutil.CreateRun(t, runs, &journal.Run{
			ProjectID: project.ID, TraceID: trace.ID, Origin: journal.RunOriginSDK, Name: name, Status: status, Mode: journal.RunModeLive,
			Output: &journal.PayloadRef{Value: json.RawMessage(`"a large output"`)},
		})
		exec(`UPDATE engine_runs SET created_at = $1 WHERE id = $2`, created.UnixMicro(), run.ID)
		if status != journal.RunStatusOpen {
			exec(`UPDATE engine_runs SET ended_at = $1 WHERE id = $2`, created.Add(time.Second).UnixMicro(), run.ID)
		}
	}
	seed("old", journal.RunStatusFailed, t0.Add(-10*24*time.Hour))
	seed("done", journal.RunStatusCompleted, t0)
	seed("wanted", journal.RunStatusFailed, t0.Add(time.Minute))
	seed("live", journal.RunStatusOpen, t0.Add(2*time.Minute))

	router := api.NewInProcessRouter(api.NewReadServer(s, runs), middleware.NewLocalProjectResolver(s))
	from := t0.In(time.FixedZone("", 19800))
	for _, tt := range []struct {
		filter tools.TraceFilter
		args   string
		want   []string
	}{
		{tools.TraceFilter{}, `{}`, []string{"live", "wanted", "done", "old"}},
		{tools.TraceFilter{StartTimeFrom: from, Status: "failed", EngineOnly: true}, `{}`, []string{"wanted"}},
		{tools.TraceFilter{StartTimeFrom: from, Status: "failed"}, `{"status":"failed","created_from":"2020-01-01T00:00:00Z"}`, []string{"wanted"}},
		{tools.TraceFilter{StartTimeFrom: from}, `{"created_from":"2026-12-01T09:01:30Z"}`, []string{"live"}},
		{tools.TraceFilter{Status: "running"}, `{}`, []string{"live"}},
		{tools.TraceFilter{Status: "running"}, `{"status":"inactive","ended":false}`, []string{"live"}},
		{tools.TraceFilter{Status: "completed"}, `{}`, []string{"done"}},
	} {
		raw, err := tools.NewDispatcher(router, tools.OnlyTraces(tt.filter)).Call(context.Background(), project.ID, "list_runs", json.RawMessage(tt.args))
		require.NoError(t, err, tt.args)
		var result struct {
			Runs []map[string]any
		}
		require.NoError(t, json.Unmarshal(raw, &result))
		names := make([]string, 0, len(result.Runs))
		for _, run := range result.Runs {
			names = append(names, run["name"].(string))
			assert.NotContains(t, run, "output", "a tool gets the metadata of a run")
		}
		assert.Equal(t, tt.want, names, "%+v %s", tt.filter, tt.args)
	}

	for filter, args := range map[string]string{"failed": `{"status":"completed"}`, "running": `{"ended":true}`, "completed": `{"status":"open"}`} {
		dispatcher := tools.NewDispatcher(router, tools.OnlyTraces(tools.TraceFilter{Status: filter}))
		_, err := dispatcher.Call(context.Background(), project.ID, "list_runs", json.RawMessage(args))
		require.ErrorIs(t, err, tools.ErrInvalidArguments, args)
	}
}
