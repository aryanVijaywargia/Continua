package digest

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testStart = time.Date(2026, 3, 14, 10, 0, 0, 0, time.UTC)

func at(seconds int) *time.Time {
	t := testStart.Add(time.Duration(seconds) * time.Second)
	return &t
}

func spanIDs(findings []SpanFinding) []string {
	ids := make([]string, len(findings))
	for i := range findings {
		ids[i] = findings[i].Span.SpanID
	}
	return ids
}

func TestBuild_FailedTrace(t *testing.T) {
	t.Parallel()
	latency := int64(1500)
	in := &Input{
		TraceStatus:    "FAILED",
		TraceStartedAt: at(0),
		Now:            *at(600),
		Spans: []Span{
			{SpanID: "root", Name: "Agent", Kind: "AGENT", Status: "FAILED", StartedAt: at(0), EndedAt: at(30)},
			{SpanID: "plan", ParentSpanID: "root", Name: "Plan", Kind: "LLM", Status: "COMPLETED", StartedAt: at(0), EndedAt: at(5), LatencyMs: &latency},
			{SpanID: "tool", ParentSpanID: "root", Name: "Tool", Kind: "TOOL", Status: "FAILED", StartedAt: at(5), EndedAt: at(25)},
			{SpanID: "query", ParentSpanID: "tool", Name: "Query", Kind: "CUSTOM", Status: "FAILED", StartedAt: at(6), EndedAt: at(20), ErrorMessage: "relation \"orders\" does not exist"},
			{SpanID: "orphan", ParentSpanID: "missing", Name: "Left open", Kind: "CUSTOM", Status: "STARTED", StartedAt: at(1)},
		},
		Events: []Event{
			{ID: "write", SpanID: "query", EventType: "effect", Timestamp: *at(10), Source: "explicit", Payload: map[string]any{
				"effect_kind": "db_write", "has_external_side_effect": true, "idempotent": false,
			}},
		},
	}

	d := Build(in)

	assert.Equal(t, 3, d.FailedSpanCount)
	require.NotNil(t, d.Failure)
	assert.Equal(t, "query", d.Failure.Span.Span.SpanID)
	assert.Equal(t, `relation "orders" does not exist`, d.Failure.Span.ErrorPreview)
	assert.Equal(t, at(20), d.Failure.FailedAt)
	assert.Equal(t, []string{"root", "tool", "query"}, spanIDs(d.Failure.Breadcrumb))
	assert.Equal(t, []string{"query"}, spanIDs(d.RootCauseCandidates), "a span with a failed child is not a root-cause candidate")
	assert.Equal(t, []string{"query", "tool", "root"}, spanIDs(d.FailingSpans))

	require.NotNil(t, d.RetrySafety)
	assert.Equal(t, "unsafe", d.RetrySafety.Classification)
	assert.Equal(t, "Recorded effect mutates external state and is explicitly non-idempotent.", d.RetrySafety.Explanation)
	require.NotNil(t, d.RetrySafety.Span)
	assert.Equal(t, "query", d.RetrySafety.Span.Span.SpanID)
	assert.Equal(t, "unsafe", d.FailingSpans[0].RetrySafety)
	assert.Equal(t, "unknown", d.FailingSpans[1].RetrySafety)
	assert.Nil(t, d.WaitStall)

	assert.Equal(t, []string{"root", "tool", "query"}, spanIDs(d.SlowestPath), "a span left open in a finished trace has no duration")
	require.NotNil(t, d.SlowestPath[0].Duration)
	assert.Equal(t, 30*time.Second, *d.SlowestPath[0].Duration)
}

func TestBuild_RunningTrace(t *testing.T) {
	t.Parallel()
	in := &Input{
		TraceStatus:    "RUNNING",
		TraceStartedAt: at(0),
		Now:            *at(60),
		Spans: []Span{
			{SpanID: "agent", Name: "Agent", Kind: "AGENT", Status: "STARTED", StartedAt: at(0)},
			{SpanID: "fast", ParentSpanID: "agent", Name: "Fast", Kind: "TOOL", Status: "COMPLETED", StartedAt: at(1), EndedAt: at(11)},
			{SpanID: "approval", ParentSpanID: "agent", Name: "Approval", Kind: "CUSTOM", Status: "STARTED", StartedAt: at(20)},
		},
		Events: []Event{
			{ID: "wait", SpanID: "approval", EventType: "wait", Timestamp: *at(21), Source: "explicit", Payload: map[string]any{
				"wait_kind": "human_approval", "phase": "entered",
			}},
		},
	}

	d := Build(in)

	assert.Nil(t, d.Failure)
	assert.Nil(t, d.RetrySafety)
	assert.Empty(t, d.FailingSpans)
	require.NotNil(t, d.WaitStall)
	assert.Equal(t, "declared_wait", d.WaitStall.Classification)
	assert.Equal(t, "human_approval", d.WaitStall.WaitKind)
	require.NotNil(t, d.WaitStall.Span)
	assert.Equal(t, "approval", d.WaitStall.Span.Span.SpanID)
	assert.Equal(t, []string{"agent", "approval"}, spanIDs(d.SlowestPath), "an open span of a running trace counts the time so far")
	assert.Equal(t, 40*time.Second, *d.SlowestPath[1].Duration)
}

func TestBuild_CapsFailingSpans(t *testing.T) {
	t.Parallel()
	in := &Input{TraceStatus: "FAILED", Now: *at(60)}
	for i := range 12 {
		in.Spans = append(in.Spans, Span{SpanID: fmt.Sprintf("span-%02d", i), Status: "FAILED", StartedAt: at(0), EndedAt: at(i)})
	}

	d := Build(in)

	assert.Equal(t, 12, d.FailedSpanCount)
	assert.Len(t, d.FailingSpans, maxFailingSpans)
	assert.Len(t, d.RootCauseCandidates, maxRootCauseCandidates)
	assert.Equal(t, "span-00", d.FailingSpans[0].Span.SpanID)
}

func TestBuild_CapsPaths(t *testing.T) {
	t.Parallel()
	in := &Input{TraceStatus: "FAILED", Now: *at(60)}
	for i := range 40 {
		in.Spans = append(in.Spans, Span{SpanID: fmt.Sprintf("span-%02d", i), Status: "COMPLETED", StartedAt: at(0), EndedAt: at(50)})
		if i > 0 {
			in.Spans[i].ParentSpanID = in.Spans[i-1].SpanID
		}
	}
	in.Spans[39].Status = "FAILED"

	d := Build(in)

	want := []string{"span-00", "span-35", "span-36", "span-37", "span-38", "span-39"}
	assert.Equal(t, want, spanIDs(d.Failure.Breadcrumb))
	assert.Equal(t, 34, d.Failure.BreadcrumbOmitted)
	assert.Equal(t, want, spanIDs(d.SlowestPath))
	assert.Equal(t, 34, d.SlowestPathOmitted)
}

func TestBuild_FailedSpansInAParentCycle(t *testing.T) {
	t.Parallel()
	d := Build(&Input{TraceStatus: "FAILED", Now: *at(60), Spans: []Span{
		{SpanID: "late", ParentSpanID: "early", Status: "FAILED", StartedAt: at(0), EndedAt: at(20)},
		{SpanID: "early", ParentSpanID: "late", Status: "FAILED", StartedAt: at(0), EndedAt: at(10)},
	}})

	assert.Equal(t, []string{"early"}, spanIDs(d.RootCauseCandidates))
}

// The call of an abandoned step did not go upstream: in the trace of an engine run the digest
// counts its span apart, and only there. Older data files have such a span as failed.
func TestBuild_AbandonedCalls(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		engineRun     bool
		status        string
		message       string
		wantFailed    []string
		wantAbandoned int
	}{
		{"in an engine run", true, "COMPLETED", abandonedCallMessage, []string{"failed"}, 1},
		{"in an older engine run", true, "FAILED", abandonedCallMessage, []string{"failed"}, 1},
		{"in an ingested trace", false, "FAILED", abandonedCallMessage, []string{"abandoned", "failed"}, 0},
		{"with another message", true, "FAILED", abandonedCallMessage + " Retry it.", []string{"abandoned", "failed"}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := Build(&Input{
				TraceStatus: "FAILED",
				EngineRun:   tt.engineRun,
				Now:         *at(60),
				Spans: []Span{
					{SpanID: "abandoned", Name: "github/merge", Kind: "TOOL", Status: tt.status, StartedAt: at(0), EndedAt: at(1), ErrorMessage: tt.message},
					{SpanID: "failed", Name: "github/merge", Kind: "TOOL", Status: "FAILED", StartedAt: at(2), EndedAt: at(3), ErrorMessage: "boom"},
				},
				Events: []Event{
					{ID: "write", SpanID: "abandoned", EventType: "effect", Timestamp: *at(0), Source: "explicit", Payload: map[string]any{
						"effect_kind": "merge", "has_external_side_effect": true, "idempotent": false,
					}},
					{ID: "end-abandoned", SpanID: "abandoned", EventType: "span_" + strings.ToLower(tt.status), Timestamp: *at(1), Source: "synthetic"},
					{ID: "end-failed", SpanID: "failed", EventType: "span_failed", Timestamp: *at(3), Source: "synthetic"},
				},
			})

			assert.Equal(t, tt.wantAbandoned, d.AbandonedCallCount)
			assert.Equal(t, len(tt.wantFailed), d.FailedSpanCount)
			assert.Equal(t, len(tt.wantFailed), d.ErrorEventCount)
			assert.Equal(t, tt.wantFailed, spanIDs(d.FailingSpans))
			assert.Equal(t, tt.wantFailed, spanIDs(d.RootCauseCandidates))
			require.NotNil(t, d.Failure)
			assert.Equal(t, tt.wantFailed[0], d.Failure.Span.Span.SpanID)
			require.NotNil(t, d.RetrySafety.Span)
			assert.Equal(t, tt.wantFailed[0], d.RetrySafety.Span.Span.SpanID, "the effect of an abandoned call does not make a retry unsafe")
		})
	}
}
