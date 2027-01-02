package journal

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/db/gen/go/enginesqlite"
	"github.com/aryanvijaywargia/continua/pkg/truncation"
)

// SpanPayload is the copy of a value that a span keeps, truncated as ingest truncates it.
type SpanPayload struct {
	Data json.RawMessage
	// OriginalSize and Reason are set when Data is truncated.
	OriginalSize *int64
	Reason       *string
}

// SpanPayload returns the copy of p for a span. It uses no transaction, as PreparePayload.
func (p *PreparedPayload) SpanPayload() SpanPayload {
	result := truncation.TruncateWithLimit(p.body, truncation.DefaultMaxBytes)
	if !result.Truncated {
		return SpanPayload{Data: result.Data}
	}
	reason := string(result.Reason)
	return SpanPayload{Data: result.Data, OriginalSize: &p.original, Reason: &reason}
}

// StepSpan is the span that shows a step in the trace UI.
type StepSpan struct {
	ProjectID uuid.UUID
	// TraceID is the run's trace (traces.id), and SpanID the step's SpanID.
	TraceID uuid.UUID
	SpanID  string
	// ParentTraceID and ParentSpanID are the external ids of the caller's own span. The
	// step's span becomes its child when the run has that trace. Without a ParentTraceID, the
	// parent is a span of the run's trace.
	ParentTraceID, ParentSpanID *string
	Name                        string
	Type                        string
	Input                       SpanPayload
	Metadata                    json.RawMessage
	Sequence                    int64
	SpanState
}

// SpanState is what changes in a step's span after it opens.
type SpanState struct {
	Status        string
	StatusMessage *string
	StartTime     time.Time
	// EndTime is nil for a span that is open.
	EndTime *time.Time
	Output  SpanPayload
}

// OpenStepSpan inserts the open span of a step and rolls the trace up. Ingest does not
// change the span: an ingested span with the same id is dropped. When the span is open
// already, because the step runs again, it gets the new parent, start, input and metadata.
func (t *Tx) OpenStepSpan(ctx context.Context, sp *StepSpan) error {
	err := t.q.OpenStepSpan(ctx, enginesqlite.OpenStepSpanParams{
		ID:                     uuid.Must(uuid.NewV7()),
		ProjectID:              sp.ProjectID,
		TraceID:                sp.TraceID,
		SpanID:                 sp.SpanID,
		ParentSpanID:           sp.ParentSpanID,
		ParentTraceID:          sp.ParentTraceID,
		Name:                   sp.Name,
		Type:                   sp.Type,
		Status:                 sp.Status,
		StatusMessage:          sp.StatusMessage,
		StartTime:              sp.StartTime.UnixMicro(),
		Input:                  spanText(sp.Input.Data),
		InputTruncated:         spanTruncated(sp.Input),
		InputOriginalSizeBytes: sp.Input.OriginalSize,
		InputTruncationReason:  sp.Input.Reason,
		Metadata:               spanText(sp.Metadata),
		Sequence:               &sp.Sequence,
		Now:                    t.now.UnixMicro(),
	})
	if err != nil {
		return fmt.Errorf("open span %s of trace %s: %w", sp.SpanID, sp.TraceID, err)
	}
	return t.rollupSpan(ctx, sp.TraceID, sp.SpanID)
}

// UpdateStepSpan writes the state of a step's span and rolls the trace up.
func (t *Tx) UpdateStepSpan(ctx context.Context, traceID uuid.UUID, spanID string, state *SpanState) error {
	updated, err := t.q.UpdateStepSpan(ctx, enginesqlite.UpdateStepSpanParams{
		Status:                  state.Status,
		StatusMessage:           state.StatusMessage,
		StartTime:               state.StartTime.UnixMicro(),
		EndTime:                 microsPtr(state.EndTime),
		Output:                  spanText(state.Output.Data),
		OutputTruncated:         spanTruncated(state.Output),
		OutputOriginalSizeBytes: state.Output.OriginalSize,
		OutputTruncationReason:  state.Output.Reason,
		Now:                     t.now.UnixMicro(),
		TraceID:                 traceID,
		SpanID:                  spanID,
	})
	if err != nil {
		return fmt.Errorf("update span %s of trace %s: %w", spanID, traceID, err)
	}
	if updated == 0 {
		return fmt.Errorf("span %s of trace %s: %w", spanID, traceID, ErrNotFound)
	}
	return t.rollupSpan(ctx, traceID, spanID)
}

func (t *Tx) rollupSpan(ctx context.Context, traceID uuid.UUID, spanID string) error {
	if err := t.Platform.RollupTrace(ctx, traceID); err != nil {
		return fmt.Errorf("roll up trace %s after span %s: %w", traceID, spanID, err)
	}
	return nil
}

func spanText(data json.RawMessage) *string {
	if data == nil {
		return nil
	}
	text := string(data)
	return &text
}

func spanTruncated(p SpanPayload) *int64 {
	truncated := flag(p.OriginalSize != nil)
	return &truncated
}
