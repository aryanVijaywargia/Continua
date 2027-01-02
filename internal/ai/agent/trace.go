package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/aryanvijaywargia/continua/internal/ingest"
	"github.com/aryanvijaywargia/continua/internal/tools"
)

// TraceProject is the project of the traces that the runs leave when the user turned that
// on (ai.Settings.TraceRuns). A run about this project leaves none, or each look at the
// traces would add one.
const TraceProject = "continua-ai"

// rootSpan is the span_id of the span that holds the others.
const rootSpan = "run"

// traceStopWait is how long Runner.Stop waits for the traces of the runs.
const traceStopWait = time.Second

// runTrace collects the spans of a run. They hold names, times, tokens and sizes, and no
// text: a question, an answer, an argument or an error can quote recorded data, which must
// not outlive its trace in another project. The chat has the text, and goes with its
// sources.
type runTrace struct {
	spans []ingest.SpanInput
}

func (t *runTrace) add(span *ingest.SpanInput, kind string, start time.Time, failure string) {
	end, status, parent := time.Now(), "completed", rootSpan
	if failure != "" {
		status, span.StatusMessage = "failed", &failure
	}
	span.ParentSpanID, span.Type, span.Status = &parent, &kind, &status
	span.StartTime, span.EndTime = start, &end
	t.spans = append(t.spans, *span)
}

// traceTurn adds the model turn that began at start, when the run had the input and output
// tokens. err is how it ended, and cause why the run's context ended, if it did. A turn
// that the user or a time limit cut is completed, with a message, as its run is: only a
// failure of the model or a stop of the server fails it.
func (r *run) traceTurn(kind string, start time.Time, input, output int64, err, cause error) {
	name, failure, message := fmt.Sprintf("turn %d", r.turns), "", ""
	if kind == KindPlan {
		name = "plan"
	}
	switch {
	case err == nil:
	case errors.Is(cause, errCancelled):
		message = "The run was cancelled."
	case errors.Is(cause, context.DeadlineExceeded):
		message = "The run reached its time limit."
	case errors.Is(cause, ErrStopping):
		failure = "The server stopped during this turn."
	default:
		failure = "The model did not finish this turn."
	}
	input, output = r.record.InputTokens-input, r.record.OutputTokens-output
	span := &ingest.SpanInput{
		SpanID: fmt.Sprintf("turn-%d", r.turns), Name: name,
		Model: &r.record.Model, Provider: &r.record.Provider, PromptTokens: &input, CompletionTokens: &output,
	}
	if message != "" {
		span.StatusMessage = &message
	}
	r.trace.add(span, "llm", start, failure)
}

// traceTool adds the tool call whose start is the step seq.
func (r *run) traceTool(seq int64, call *toolCall, result *toolResult) {
	name, failure := call.Name, ""
	if _, known := tools.Lookup(name); !known {
		// The model made the name up.
		name = "unknown tool"
	}
	if result.failed {
		failure = "The tool call failed."
	}
	r.trace.add(&ingest.SpanInput{
		SpanID: fmt.Sprintf("tool-%d", seq), Name: name,
		Input:  map[string]any{"bytes": len(call.Input)},
		Output: map[string]any{"bytes": len(result.content), "records": len(result.refs)},
	}, "tool", time.Now().Add(-result.took), failure)
}

// storeTrace stores the trace of a run that ended. A failure is only in the server log.
func (r *Runner) storeTrace(job *run) {
	if job.trace == nil {
		return
	}
	ctx, stop := context.WithTimeout(r.traces, saveTimeout)
	defer stop()
	defer func() {
		if p := recover(); p != nil {
			_ = panicError(ctx, p)
		}
	}()
	project, err := r.store.GetOrCreateProjectByName(ctx, TraceProject)
	if err == nil && project.ID != job.projectID {
		_, err = r.ingest.Ingest(ctx, project.ID, job.traceBatch())
	}
	if err != nil {
		slog.WarnContext(ctx, "store the trace of an AI run", "run_id", job.record.ID, "err", err)
	}
}

// traceBatch returns the run as one trace. The runs of a chat are a session. A failed or
// interrupted run is a failed trace; a run that ended done, at a limit or cancelled is a
// completed one. metadata.run_status has the run's own status.
func (r *run) traceBatch() *ingest.IngestRequest {
	id, session := r.record.ID.String(), r.record.ThreadID.String()
	name, status, agentType := "investigate", "completed", "agent"
	if r.thread.ScopeKind != ScopeProject {
		name = r.thread.ScopeKind + " copilot"
	}
	if r.record.Status == statusFailed || r.record.Status == statusInterrupted {
		status = "failed"
	}
	metadata := map[string]any{
		"run_status": r.record.Status, "mode": r.record.Mode, "chat_id": session,
		"project_id": r.projectID.String(), "scope_kind": r.thread.ScopeKind,
	}
	if r.thread.ScopeID != "" {
		metadata["scope_id"] = r.thread.ScopeID
	}
	spans := append([]ingest.SpanInput{{
		SpanID: rootSpan, Name: name, Type: &agentType, Status: &status, StartTime: r.record.StartedAt, EndTime: r.record.FinishedAt,
	}}, r.trace.spans...)
	for i := range spans {
		spans[i].TraceID = id
	}
	return &ingest.IngestRequest{
		BatchKey: "ai-run-" + id,
		Traces: []ingest.TraceInput{{
			TraceID: id, SessionID: &session, Name: &name, Status: &status,
			StartTime: &r.record.StartedAt, EndTime: r.record.FinishedAt, Metadata: metadata,
		}},
		Spans: spans,
	}
}
