package digest

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// A clock that went back gives no negative duration: not of a run, of a call or of a span.
func TestDurationsAfterAClockJump(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	before := start.Add(-time.Minute)
	run := BuildRun(&RunInput{Now: start, Run: &journal.RunDetail{
		Run: journal.Run{CreatedAt: start, EndedAt: &before},
		Steps: []journal.Step{
			{Seq: 1, Status: journal.StepStatusCompleted, StartedAt: &start, EndedAt: &before},
			{Seq: 2, Status: journal.StepStatusRunning, StartedAt: &start},
		},
	}})
	assert.Zero(t, run.Duration)
	require.Len(t, run.Calls, 2)
	for _, call := range run.Calls {
		assert.Equal(t, time.Duration(0), *call.Duration)
	}

	trace := Build(&Input{TraceStatus: statusRunning, Now: before, Spans: []Span{{SpanID: "s1", Status: "RUNNING", StartedAt: &start}}})
	require.Len(t, trace.SlowestPath, 1)
	assert.Equal(t, time.Duration(0), *trace.SlowestPath[0].Duration)
}
