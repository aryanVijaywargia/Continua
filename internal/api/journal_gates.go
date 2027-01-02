package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// The gates of engine v2 (#588): the inbox list and count, a gate, the wait for its
// decision and the decision. internal/engine/gates decides; the handlers here read
// requests and write answers.

// The bounds of the wait_ms of waitGate and claimCall.
const (
	defaultGateWait = 25 * time.Second
	maxGateWait     = 55 * time.Second
)

// localDecider is who decides on a server with one trusted local operator (D12).
const localDecider = "local"

// ListGates implements ServerInterface.
func (s *Server) ListGates(w http.ResponseWriter, r *http.Request, params ListGatesParams) {
	reads, projectID, ok := s.journalReads(w, r)
	if !ok || !validGateFilter(w, params.Status, params.Kind) {
		return
	}
	if err := enumParamError("order", params.Order, GateOrderNewest, GateOrderExpiry); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	limit, offset := normalizePagination(params.Limit, params.Offset)
	list, err := reads.ListGates(r.Context(), journal.GateFilter{
		ProjectID: projectID, Status: (*journal.GateStatus)(params.Status), Kind: (*journal.GateKind)(params.Kind),
		RunID: params.RunId, ByExpiry: params.Order != nil && *params.Order == GateOrderExpiry, Limit: int(limit), Offset: int(offset),
	})
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	out := GateList{Gates: make([]Gate, len(list.Gates)), Total: list.Total}
	for i := range list.Gates {
		out.Gates[i] = gateToAPI(&list.Gates[i])
	}
	writeJSON(w, http.StatusOK, out)
}

// CountGates implements ServerInterface. It is a read, so it creates no engine table.
func (s *Server) CountGates(w http.ResponseWriter, r *http.Request, params CountGatesParams) {
	reads, projectID, ok := s.journalReads(w, r)
	if !ok || !validGateFilter(w, params.Status, params.Kind) {
		return
	}
	count, err := reads.CountGates(r.Context(), journal.GateFilter{
		ProjectID: projectID, Status: (*journal.GateStatus)(params.Status), Kind: (*journal.GateKind)(params.Kind),
	})
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, GateCount{Count: count})
}

// validGateFilter answers 400 and returns false for a filter value that the contract
// does not list.
func validGateFilter(w http.ResponseWriter, status *GateStatus, kind *GateKind) bool {
	for _, err := range []error{
		enumParamError("status", status, GateStatusPending, GateStatusApproved, GateStatusRejected, GateStatusExpired,
			GateStatusCancelled, GateStatusConsumed),
		enumParamError("kind", kind, GateKindApproval, GateKindDivergence, GateKindInDoubt),
	} {
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return false
		}
	}
	return true
}

// GetGate implements ServerInterface.
func (s *Server) GetGate(w http.ResponseWriter, r *http.Request, id GateId, _ GetGateParams) {
	reads, projectID, ok := s.journalReads(w, r)
	if !ok {
		return
	}
	gateID, ok := parseGateID(w, id)
	if !ok {
		return
	}
	g, err := reads.GetGate(r.Context(), projectID, gateID)
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, gateToAPI(&g))
}

// WaitGate implements ServerInterface. It holds the request until the gate is no longer
// pending, wait_ms passes, the client goes or the server stops.
func (s *Server) WaitGate(w http.ResponseWriter, r *http.Request, id GateId, params WaitGateParams) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	gateID, ok := parseGateID(w, id)
	if !ok {
		return
	}
	wait, ok := gateWait(w, params.WaitMs)
	if !ok {
		return
	}
	g, err := gates.Wait(r.Context(), engine, projectID, gateID, wait)
	switch {
	case err != nil:
		writeEngineV2Error(w, r, err)
	case g.Status == journal.GateStatusPending:
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusOK, gateToAPI(&g))
	}
}

// gateWait returns the wait of a wait_ms, or answers 400 and returns false.
func gateWait(w http.ResponseWriter, waitMs *int) (time.Duration, bool) {
	wait := defaultGateWait
	if waitMs != nil {
		wait = time.Duration(*waitMs) * time.Millisecond
	}
	if wait < 0 || wait > maxGateWait {
		writeError(w, http.StatusBadRequest, "invalid_request",
			fmt.Sprintf("wait_ms is from 0 to %d", maxGateWait.Milliseconds()))
		return 0, false
	}
	return wait, true
}

// DecideGate implements ServerInterface.
func (s *Server) DecideGate(w http.ResponseWriter, r *http.Request, id GateId) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	gateID, ok := parseGateID(w, id)
	if !ok {
		return
	}
	var req struct {
		GateDecisionRequest
		// EditedArgs and Result keep the digits of large numbers, which the generated
		// fields lose.
		EditedArgs json.RawMessage `json:"edited_args"`
		Result     json.RawMessage `json:"result"`
	}
	if !decodeEngineRequest(w, r, &req) {
		return
	}
	// A client that writes each field sends null for the ones without a value. Only a
	// supplied result can be null.
	if string(req.EditedArgs) == "null" {
		req.EditedArgs = nil
	}
	if string(req.Result) == "null" && req.Verdict != GateVerdictSupplyResult {
		req.Result = nil
	}
	var scope journal.GateScope
	if req.Scope != nil {
		scope = journal.GateScope(*req.Scope)
	}
	g, err := gates.Decide(r.Context(), engine, projectID, gateID, &gates.Decision{
		ID: req.DecisionId, Verdict: journal.GateVerdict(req.Verdict), Scope: scope,
		EditedArgs: req.EditedArgs, Result: req.Result, CandidateSeq: req.CandidateSeq, Comment: req.Comment,
		DecidedBy: localDecider,
	})
	var conflict *gates.ConflictError
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, gateToAPI(&g))
	case errors.As(err, &conflict):
		code := "gate_closed"
		if conflict.Gate.Decision != nil {
			code = "gate_decided"
		}
		stored := gateToAPI(&conflict.Gate)
		writeJSON(w, http.StatusConflict, GateConflictError{Code: code, Message: conflict.Error(), Gate: &stored})
	case errors.Is(err, gates.ErrInvalidDecision):
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
	case errors.Is(err, journal.ErrPayloadTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large",
			"A value of the decision is over 8 MiB, and nothing was stored.")
	default:
		writeEngineV2Error(w, r, err)
	}
}

// parseGateID returns the gate id of the path. An id that is not a UUID names no gate,
// so it answers 404.
func parseGateID(w http.ResponseWriter, id GateId) (uuid.UUID, bool) {
	gateID, err := uuid.Parse(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "not_found", "gate "+id+": not found")
		return uuid.Nil, false
	}
	return gateID, true
}
