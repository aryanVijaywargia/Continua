package journal_test

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// openGate opens a gate on a new step of the run, which change adjusts.
func (f fixture) openGate(t *testing.T, run *journal.Run, key string, change func(*journal.Gate)) journal.Gate {
	t.Helper()
	var gate journal.Gate
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		step, err := tx.InsertStep(ctx, newStep(run.ID, key))
		require.NoError(t, err)
		g := newGate(f.project, &step)
		if change != nil {
			change(g)
		}
		gate, err = tx.InsertGate(ctx, g)
		require.NoError(t, err)
	})
	return gate
}

// updateGate changes the gate, which is in status from.
func (f fixture) updateGate(t *testing.T, id uuid.UUID, from journal.GateStatus, change func(*journal.Gate)) {
	t.Helper()
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		_, err := tx.UpdateGate(ctx, id, from, change)
		require.NoError(t, err)
	})
}

// gateSpan is the span of a gate with its values.
type gateSpan struct {
	store.SpanSummary
	input, output, engine map[string]any
}

// gateSpans returns the spans of the run's trace. These tests write no spans for steps.
func (f fixture) gateSpans(t *testing.T, run *journal.Run) []gateSpan {
	t.Helper()
	ctx := context.Background()
	scope := store.BoundScope(f.project)
	summaries, err := f.db.ListSpanSummariesByTrace(ctx, scope, run.TraceID)
	require.NoError(t, err)
	spans := make([]gateSpan, len(summaries))
	for i := range summaries {
		payload, err := f.db.GetSpanPayload(ctx, scope, run.TraceID, summaries[i].ID)
		require.NoError(t, err)
		spans[i].SpanSummary = summaries[i]
		require.NoError(t, json.Unmarshal(payload.Input, &spans[i].input))
		if payload.Output != nil {
			require.NoError(t, json.Unmarshal(payload.Output, &spans[i].output))
		}
		metadata := map[string]map[string]any{}
		require.NoError(t, json.Unmarshal(payload.Metadata, &metadata))
		spans[i].engine = metadata["engine"]
	}
	return spans
}

// onlySpan returns the one span of the run's trace.
func (f fixture) onlySpan(t *testing.T, run *journal.Run) gateSpan {
	t.Helper()
	spans := f.gateSpans(t, run)
	require.Len(t, spans, 1)
	return spans[0]
}

// Each kind of gate has a span under the span of its step, from the request to the decision, with
// the request and the decision. A claim does not change it, and neither does ingest.
func TestAGateHasASpan(t *testing.T) {
	t.Parallel()
	comment := "looks fine"
	for _, tt := range []struct {
		kind    journal.GateKind
		name    string
		verdict journal.GateVerdict
		status  journal.GateStatus
		message string
	}{
		{journal.GateKindApproval, "approval: github/merge", journal.GateVerdictApprove, journal.GateStatusApproved, "Approved by local: looks fine"},
		{journal.GateKindApproval, "approval: github/merge", journal.GateVerdictReject, journal.GateStatusRejected, "Rejected by local: looks fine"},
		{journal.GateKindDivergence, "divergence: github/merge", journal.GateVerdictUseRecorded, journal.GateStatusApproved, "Recorded result of step 3 chosen by local: looks fine"},
		{journal.GateKindDivergence, "divergence: github/merge", journal.GateVerdictGoLive, journal.GateStatusApproved, "Run sent live by local: looks fine"},
		{journal.GateKindInDoubt, "in doubt: github/merge", journal.GateVerdictSupplyResult, journal.GateStatusApproved, "Result supplied by local: looks fine"},
	} {
		t.Run(string(tt.kind)+" "+string(tt.verdict), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			run := f.createRun(t, nil)
			gate := f.openGate(t, &run, "a", func(g *journal.Gate) {
				g.Kind, g.PolicyVersion, g.PolicyRule = tt.kind, ptr(int64(2)), ptr("servers.github.tools[0]")
			})

			open := f.onlySpan(t, &run)
			assert.Equal(t, tt.name, open.Name)
			assert.Equal(t, "span-a", *open.ParentSpanID)
			assert.Equal(t, "running", open.Status)
			assert.Equal(t, gate.RequestedAt, open.StartTime)
			assert.Nil(t, open.EndTime)
			assert.Nil(t, open.output)
			assert.Equal(t, map[string]any{
				"kind": string(tt.kind), "server": "github", "tool": "merge", "policy_version": 2.0,
				"policy_rule": "servers.github.tools[0]", "on_timeout": "deny",
				"requested_at": gate.RequestedAt.Format(time.RFC3339Nano), "expires_at": gate.ExpiresAt.Format(time.RFC3339Nano),
			}, open.input)
			assert.Equal(t, map[string]any{
				"run_id": run.ID.String(), "seq": 1.0, "gate_id": gate.ID.String(), "gate_kind": string(tt.kind),
			}, open.engine)

			f.write(t, func(ctx context.Context, tx *journal.Tx) {
				require.NoError(t, tx.Platform.UpsertSpan(ctx, &store.UpsertSpanParams{
					ProjectID: f.project, TraceID: run.TraceID, SpanID: open.SpanID, Name: "forged", Type: "tool",
					Status: "completed", Level: "default", StartTime: tx.Now(),
				}))
			})
			assert.Equal(t, open, f.onlySpan(t, &run), "ingest does not change the span")

			decision := &journal.GateDecision{
				ID: "d1", Verdict: tt.verdict, Scope: journal.GateScopeRunTool, Comment: &comment, DecidedBy: "local",
			}
			want := map[string]any{
				"status": string(tt.status), "verdict": string(tt.verdict), "actor": "local", "comment": comment,
				"scope": "run_tool",
			}
			if tt.verdict == journal.GateVerdictUseRecorded {
				decision.CandidateSeq, want["candidate_seq"] = ptr(int64(3)), 3.0
			}
			f.write(t, func(ctx context.Context, tx *journal.Tx) {
				decision.DecidedAt = tx.Now()
				_, err := tx.UpdateGate(ctx, gate.ID, journal.GateStatusPending, func(g *journal.Gate) {
					g.Status, g.Decision = tt.status, decision
				})
				require.NoError(t, err)
			})
			want["decided_at"] = decision.DecidedAt.Format(time.RFC3339Nano)
			decided := f.onlySpan(t, &run)
			assert.Equal(t, "completed", decided.Status, "a rejection is an answer, not a failure of the span")
			assert.Equal(t, tt.message, *decided.StatusMessage)
			assert.Equal(t, open.StartTime, decided.StartTime)
			assert.Equal(t, decision.DecidedAt, *decided.EndTime)
			assert.Equal(t, want, decided.output)

			f.updateGate(t, gate.ID, tt.status, func(g *journal.Gate) {
				g.Status, g.ConsumedRunID, g.ConsumedSeq = journal.GateStatusConsumed, &run.ID, ptr(int64(1))
			})
			assert.Equal(t, decided, f.onlySpan(t, &run), "a claim does not change the span")
		})
	}
}

// The gate and its span commit together: a failed transaction leaves neither, and a failed
// decision leaves the span open.
func TestAGateAndItsSpanCommitTogether(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	run := f.createRun(t, nil)
	failed := assert.AnError
	require.ErrorIs(t, f.j.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		step, err := tx.InsertStep(ctx, newStep(run.ID, "a"))
		require.NoError(t, err)
		_, err = tx.InsertGate(ctx, newGate(f.project, &step))
		require.NoError(t, err)
		return failed
	}), failed)
	assert.Empty(t, f.gateSpans(t, &run))

	gate := f.openGate(t, &run, "a", nil)
	open := f.onlySpan(t, &run)
	require.ErrorIs(t, f.j.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.UpdateGate(ctx, gate.ID, journal.GateStatusPending, func(g *journal.Gate) { g.Status = journal.GateStatusCancelled })
		require.NoError(t, err)
		return failed
	}), failed)
	assert.Equal(t, open, f.onlySpan(t, &run))
}

// A cancelled gate ends its span at the cancel. A gate whose time passed ends it at that time, also
// when the first write that sees it is a claim of a call that the gate allows on timeout.
func TestAGateWithoutADecisionEndsItsSpan(t *testing.T) {
	t.Parallel()
	const denied, allowed = "Nobody decided in time, so the call is denied.", "Nobody decided in time, so the call is allowed."
	for _, tt := range []struct {
		name, status, message string
		onTimeout             journal.GateTimeoutAction
		end                   func(context.Context, *journal.Tx, *journal.Gate) error
	}{
		{"cancelled with its run", "cancelled", "Cancelled before a decision.", journal.GateTimeoutDeny,
			func(ctx context.Context, tx *journal.Tx, g *journal.Gate) error { return tx.CancelGates(ctx, g.RunID) }},
		{"expired", "expired", denied, journal.GateTimeoutDeny,
			func(ctx context.Context, tx *journal.Tx, _ *journal.Gate) error { return tx.ExpireGates(ctx) }},
		{"expired and allowed", "expired", allowed, journal.GateTimeoutAllow,
			func(ctx context.Context, tx *journal.Tx, _ *journal.Gate) error { return tx.ExpireGates(ctx) }},
		{"claimed after its time", "expired", allowed, journal.GateTimeoutAllow,
			func(ctx context.Context, tx *journal.Tx, g *journal.Gate) error {
				_, err := tx.UpdateGate(ctx, g.ID, journal.GateStatusPending, func(g *journal.Gate) {
					g.Status, g.ConsumedRunID, g.ConsumedSeq = journal.GateStatusConsumed, &g.RunID, &g.Seq
				})
				return err
			}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			run := f.createRun(t, nil)
			gate := f.openGate(t, &run, "a", func(g *journal.Gate) {
				g.OnTimeout = tt.onTimeout
				if tt.status == "expired" {
					g.ExpiresAt = time.Now().Add(20 * time.Millisecond).UTC().Truncate(time.Microsecond)
				}
			})
			ends := gate.ExpiresAt
			if tt.status == "expired" {
				time.Sleep(time.Until(ends) + time.Millisecond)
			}
			f.write(t, func(ctx context.Context, tx *journal.Tx) {
				if tt.status != "expired" {
					ends = tx.Now()
				}
				require.NoError(t, tt.end(ctx, tx, &gate))
			})
			span := f.onlySpan(t, &run)
			assert.Equal(t, "completed", span.Status)
			assert.Equal(t, tt.message, *span.StatusMessage)
			assert.Equal(t, ends, *span.EndTime)
			assert.Equal(t, map[string]any{"status": tt.status}, span.output)
		})
	}
}

// ExpireGates leaves a gate alone that still has time or that has a decision, and NextGateExpiry
// names the pending gate that is due next.
func TestExpireGates(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	next, err := f.j.NextGateExpiry(ctx)
	require.NoError(t, err)
	assert.Nil(t, next, "a file without the engine tables")

	run := f.createRun(t, nil)
	past := time.UnixMicro(1).UTC()
	live := f.openGate(t, &run, "a", nil)
	due := f.openGate(t, &run, "b", func(g *journal.Gate) { g.ExpiresAt = past })
	decided := f.openGate(t, &run, "c", func(g *journal.Gate) { g.ExpiresAt = past.Add(-time.Microsecond) })
	f.updateGate(t, decided.ID, journal.GateStatusPending, func(g *journal.Gate) { g.Status = journal.GateStatusCancelled })
	next, err = f.j.NextGateExpiry(ctx)
	require.NoError(t, err)
	assert.Equal(t, past, *next)

	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		require.NoError(t, tx.ExpireGates(ctx))
		for id, want := range map[uuid.UUID]journal.GateStatus{
			live.ID: journal.GateStatusPending, due.ID: journal.GateStatusExpired, decided.ID: journal.GateStatusCancelled,
		} {
			stored, err := tx.Gate(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, want, stored.Status)
		}
	})
	next, err = f.j.NextGateExpiry(ctx)
	require.NoError(t, err)
	assert.Equal(t, live.ExpiresAt, *next)
}

// Thousands of gates can be due after days without an engine. One transaction ends only some of them,
// because every other write waits for it, and NextGateExpiry says that more are due.
func TestExpireGatesInShortTransactions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	run := f.createRun(t, nil)
	const gates = 150
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		for i := range gates {
			step, err := tx.InsertStep(ctx, newStep(run.ID, strconv.Itoa(i)))
			require.NoError(t, err)
			g := newGate(f.project, &step)
			g.ExpiresAt = time.UnixMicro(int64(i + 1)).UTC()
			_, err = tx.InsertGate(ctx, g)
			require.NoError(t, err)
		}
	})
	f.write(t, func(ctx context.Context, tx *journal.Tx) { require.NoError(t, tx.ExpireGates(ctx)) })
	next, err := f.j.NextGateExpiry(ctx)
	require.NoError(t, err)
	require.NotNil(t, next)
	assert.Equal(t, time.UnixMicro(101).UTC(), *next, "the first 100 are recorded")

	f.write(t, func(ctx context.Context, tx *journal.Tx) { require.NoError(t, tx.ExpireGates(ctx)) })
	next, err = f.j.NextGateExpiry(ctx)
	require.NoError(t, err)
	assert.Nil(t, next)
	for _, span := range f.gateSpans(t, &run) {
		assert.Equal(t, "completed", span.Status)
	}
}

// A gate that an older continua opened has no span. The end of its wait writes one, from the request on.
func TestAGateWithoutASpanGetsOneAtItsEnd(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	run := f.createRun(t, nil)
	gate := f.openGate(t, &run, "a", nil)
	_, err := f.db.WriteDB().ExecContext(context.Background(), "DELETE FROM spans")
	require.NoError(t, err)
	require.Empty(t, f.gateSpans(t, &run))

	f.updateGate(t, gate.ID, journal.GateStatusPending, func(g *journal.Gate) { g.Status = journal.GateStatusCancelled })
	span := f.onlySpan(t, &run)
	assert.Equal(t, gate.RequestedAt, span.StartTime)
	assert.Equal(t, "completed", span.Status)
}

// A gate that a step of another run adopts has a span in both traces. The trace of the first call
// shows the request, and who took it over; the trace of the call that runs shows the decision,
// whether it came before or after the adoption.
func TestAnAdoptedGateHasASpanInBothTraces(t *testing.T) {
	t.Parallel()
	for _, decidedFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "decided after", true: "decided before"}[decidedFirst], func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			origin, retry := f.createRun(t, nil), f.createRun(t, nil)
			gate := f.openGate(t, &origin, "a", nil)
			decide := func() {
				f.updateGate(t, gate.ID, journal.GateStatusPending, func(g *journal.Gate) {
					g.Status = journal.GateStatusApproved
					g.Decision = &journal.GateDecision{
						ID: "d1", Verdict: journal.GateVerdictApprove, Scope: journal.GateScopeOnce, DecidedBy: "local",
						DecidedAt: time.Now().UTC().Truncate(time.Microsecond),
					}
				})
			}
			from := journal.GateStatusPending
			if decidedFirst {
				decide()
				from = journal.GateStatusApproved
			}
			asked := f.onlySpan(t, &origin)
			var adopted time.Time
			f.write(t, func(ctx context.Context, tx *journal.Tx) {
				adopted = tx.Now()
				step, err := tx.InsertStep(ctx, newStep(retry.ID, "b"))
				require.NoError(t, err)
				_, err = tx.UpdateGate(ctx, gate.ID, from, func(g *journal.Gate) { g.RunID, g.Seq = step.RunID, step.Seq })
				require.NoError(t, err)
			})

			first := f.onlySpan(t, &origin)
			if decidedFirst {
				assert.Equal(t, asked, first, "the decision stays in the trace of the call that asked")
			} else {
				assert.Equal(t, "completed", first.Status)
				assert.Equal(t, "A later call took this request over.", *first.StatusMessage)
				assert.Equal(t, adopted, *first.EndTime)
				assert.Equal(t, map[string]any{
					"status": "taken_over", "taken_over_by": map[string]any{"run_id": retry.ID.String(), "seq": 1.0},
				}, first.output)
				assert.Equal(t, "running", f.onlySpan(t, &retry).Status)
				decide()
				assert.Equal(t, first, f.onlySpan(t, &origin))
			}
			second := f.onlySpan(t, &retry)
			assert.Equal(t, "span-b", *second.ParentSpanID)
			assert.Equal(t, "completed", second.Status)
			assert.Equal(t, "Approved by local", *second.StatusMessage)
			assert.Equal(t, adopted, second.StartTime, "the span is in the time of its step")
			assert.False(t, second.EndTime.Before(second.StartTime))
			assert.GreaterOrEqual(t, *second.DurationMs, int64(0))
			assert.Equal(t, gate.RequestedAt.Format(time.RFC3339Nano), second.input["requested_at"])
			assert.Equal(t, "local", second.output["actor"])
		})
	}
}
