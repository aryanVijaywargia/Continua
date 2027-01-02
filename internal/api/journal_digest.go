package api

import (
	"net/http"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/aryanvijaywargia/continua/internal/ai/redact"
	"github.com/aryanvijaywargia/continua/internal/digest"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// GetRunDigest implements ServerInterface. It returns a compact outline of one run.
func (s *Server) GetRunDigest(w http.ResponseWriter, r *http.Request, id openapi_types.UUID, _ GetRunDigestParams) {
	reads, projectID, ok := s.journalReads(w, r)
	if !ok {
		return
	}
	run, err := reads.GetRun(r.Context(), projectID, id)
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	scope := store.BoundScope(projectID)
	trace, ok := s.getScopedTrace(r.Context(), w, scope, run.TraceID)
	if !ok {
		return
	}
	spans, err := s.store.ListSpanSummariesByTrace(r.Context(), scope, run.TraceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal_error", "Failed to list spans")
		return
	}
	d := digest.BuildRun(&digest.RunInput{
		Run: &run, TraceName: deref(trace.Name), Now: time.Now(), Redact: redact.FromContext(r.Context()),
	})
	writeJSON(w, http.StatusOK, runDigestToAPI(&run, &trace, spans, d))
}

func runDigestToAPI(run *journal.RunDetail, trace *store.TraceRead, spans []store.SpanSummary, d *digest.RunDigest) RunDigest {
	spanIDs := make(map[string]uuid.UUID, len(spans))
	for i := range spans {
		spanIDs[spans[i].SpanID] = spans[i].ID
	}
	traceSummary := digestTraceToAPI(trace)
	traceSummary.Name = d.TraceName
	resp := RunDigest{
		Run: RunDigestRun{
			Id:               run.ID,
			TraceId:          run.TraceID,
			SessionId:        run.SessionID,
			Name:             d.Name,
			Origin:           RunOrigin(run.Origin),
			Status:           RunStatus(run.Status),
			Mode:             RunMode(run.Mode),
			SourceRunId:      run.SourceRunID,
			ReplayThroughSeq: run.ReplayThroughSeq,
			StartedAt:        run.CreatedAt,
			EndedAt:          run.EndedAt,
			LastCallAt:       run.LastCallAt,
			DurationMs:       int64Ptr(d.Duration.Milliseconds()),
		},
		Trace: traceSummary,
		Totals: RunDigestTotals{
			CallCount:        d.Totals.Calls,
			WriteCount:       d.Totals.Writes,
			FailedCount:      d.Totals.Failed,
			InDoubtCount:     d.Totals.InDoubt,
			OpenCount:        d.Totals.Open,
			AbandonedCount:   d.Totals.Abandoned,
			ResumedCount:     d.Totals.Resumed,
			ReplayedCount:    d.Totals.Replayed,
			DivergedCount:    d.Totals.Diverged,
			GateCount:        d.Totals.Gates,
			PendingGateCount: d.Totals.PendingGates,
			TokensIn:         trace.TotalTokensIn,
			TokensOut:        trace.TotalTokensOut,
			CostUsd:          traceToAPI(trace).TotalCostUsd,
		},
		NotableCalls: digestCallsToAPI(run.TraceID, spanIDs, d.NotableCalls),
		Calls:        digestCallsToAPI(run.TraceID, spanIDs, d.Calls),
		CallsOmitted: d.CallsOmitted,
	}
	if run.SourceRunID != nil {
		resp.Run.ReplayReleased = &run.ReplayReleased
	}
	if undo := d.Totals.Undo; len(undo) > 0 {
		resp.Totals.Undo = &RunDigestUndo{
			Available:    undo[journal.UndoStateAvailable],
			Manual:       undo[journal.UndoStateManual],
			Irreversible: undo[journal.UndoStateIrreversible],
			Queued:       undo[journal.UndoStateQueued],
			Done:         undo[journal.UndoStateDone],
			Failed:       undo[journal.UndoStateFailed],
		}
	}
	if d.Failure != nil {
		resp.Failure = &RunDigestFailure{
			ErrorPreview: stringPtr(d.Failure.ErrorPreview), LastFailedSeq: d.Failure.LastFailedSeq,
		}
	}
	return resp
}

func digestCallsToAPI(traceID uuid.UUID, spanIDs map[string]uuid.UUID, findings []digest.CallFinding) []RunDigestCall {
	calls := make([]RunDigestCall, len(findings))
	for i := range findings {
		finding := &findings[i]
		st := finding.Step
		call := RunDigestCall{
			TraceId:        traceID,
			SpanId:         st.SpanID,
			Seq:            st.Seq,
			Name:           finding.Name,
			Kind:           StepKind(st.Kind),
			Effect:         StepEffect(st.Effect),
			Status:         StepStatus(st.Status),
			IsError:        trueOrNil(st.IsError),
			ErrorPreview:   stringPtr(finding.ErrorPreview),
			Resumed:        trueOrNil(st.Resumed),
			Diverged:       trueOrNil(st.Diverged),
			SourceSeq:      st.SourceSeq,
			CompensatesSeq: st.CompensatesSeq,
		}
		if id, ok := spanIDs[st.SpanID]; ok {
			call.SpanUuid = &id
		}
		if st.Attempt > 1 {
			call.Attempt = &st.Attempt
		}
		if finding.Duration != nil {
			call.DurationMs = int64Ptr(finding.Duration.Milliseconds())
		}
		if st.UndoState != journal.UndoStateNone {
			state := UndoState(st.UndoState)
			call.UndoState = &state
		}
		if finding.Gate != nil {
			call.Gate = digestGateToAPI(finding.Gate)
		}
		calls[i] = call
	}
	return calls
}

func digestGateToAPI(finding *digest.GateFinding) *RunDigestGate {
	g := finding.Gate
	gate := &RunDigestGate{
		Kind:        GateKind(g.Kind),
		Status:      GateStatus(g.Status),
		PolicyRule:  stringPtr(finding.PolicyRule),
		RequestedAt: g.RequestedAt,
	}
	if g.Status == journal.GateStatusPending {
		gate.ExpiresAt = &g.ExpiresAt
	}
	if d := g.Decision; d != nil {
		verdict, scope := GateVerdict(d.Verdict), GateScope(d.Scope)
		gate.Verdict, gate.Scope = &verdict, &scope
		gate.EditedInput = trueOrNil(d.EditedInput != nil)
		gate.CandidateSeq = d.CandidateSeq
		gate.CommentPreview = stringPtr(finding.Comment)
		gate.DecidedBy, gate.DecidedAt = &finding.DecidedBy, &d.DecidedAt
	}
	return gate
}

// trueOrNil leaves a flag that is false out of the answer.
func trueOrNil(flag bool) *bool {
	if !flag {
		return nil
	}
	return &flag
}
