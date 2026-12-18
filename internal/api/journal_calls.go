package api

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/engine/calls"
	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/supervisor"
)

// The runs and the call protocol of engine v2 (#455). internal/engine/calls decides; the
// handlers here read requests and write answers.

// maxEngineRequestBytes bounds the body of an engine v2 request. It is far over
// journal.MaxPayloadBytes, so that the result of a call that ran is seldom refused: the
// journal keeps the start of a result over its own limit.
const maxEngineRequestBytes = 64 << 20

// decodeEngineRequest decodes a body that can hold a payload.
func decodeEngineRequest(w http.ResponseWriter, r *http.Request, dest any) bool {
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEngineRequestBytes)).Decode(dest)
	switch {
	case err == nil:
		return true
	case isMaxBytesError(err):
		writeError(w, http.StatusRequestEntityTooLarge, "request_too_large", "The request is over 64 MiB.")
	default:
		writeError(w, http.StatusBadRequest, "invalid_json", "Failed to parse request body: "+err.Error())
	}
	return false
}

// engineV2Project returns the engine and the project of the request, or answers and
// returns false.
func (s *Server) engineV2Project(w http.ResponseWriter, r *http.Request) (*supervisor.Supervisor, uuid.UUID, bool) {
	engine, ok := s.engineV2(w)
	if !ok {
		return nil, uuid.Nil, false
	}
	projectID, ok := requestProjectID(w, r)
	return engine, projectID, ok
}

// journalReads returns the journal to read from and the project of the request, or
// answers and returns false. It does not start the engine.
func (s *Server) journalReads(w http.ResponseWriter, r *http.Request) (*journal.Store, uuid.UUID, bool) {
	projectID, ok := requestProjectID(w, r)
	if !ok {
		return nil, uuid.Nil, false
	}
	if s.journal != nil {
		return s.journal, projectID, true
	}
	engine, ok := s.engineV2(w)
	if !ok {
		return nil, uuid.Nil, false
	}
	reads, err := engine.Journal(r.Context())
	if err != nil {
		writeEngineV2Error(w, r, err)
		return nil, uuid.Nil, false
	}
	return reads, projectID, true
}

// CreateRun implements ServerInterface.
func (s *Server) CreateRun(w http.ResponseWriter, r *http.Request) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	var req CreateRunRequest
	if !decodeJSONRequest(w, r, &req) {
		return
	}
	if req.Name == "" || req.RunKey != nil && *req.RunKey == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "name is required, and run_key cannot be empty")
		return
	}
	if err := enumParamError("origin", &req.Origin, RunOriginGateway, RunOriginSdk); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	run := &journal.Run{
		ProjectID: projectID, Origin: journal.RunOrigin(req.Origin), Name: req.Name, RunKey: req.RunKey,
		CaptureGroup: req.CaptureGroup,
	}
	if req.Launch != nil {
		run.Launch = &journal.Launch{Argv: req.Launch.Argv, Cwd: req.Launch.Cwd}
	}
	if req.Process != nil && fromLoopback(r) { // or it is a process of another machine
		run.Process = &journal.Process{PID: req.Process.Pid, StartTime: req.Process.StartTime}
	}
	created, err := calls.CreateRun(r.Context(), engine, run, traceContextFromAPI(req.TraceContext))
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, runToAPI(&created))
}

// ListRuns implements ServerInterface.
func (s *Server) ListRuns(w http.ResponseWriter, r *http.Request, params ListRunsParams) {
	reads, projectID, ok := s.journalReads(w, r)
	if !ok {
		return
	}
	for _, err := range []error{
		enumParamError("status", params.Status, RunStatusArmed, RunStatusOpen, RunStatusWaitingGate,
			RunStatusCompleted, RunStatusFailed, RunStatusCancelled),
		enumParamError("origin", params.Origin, RunOriginGateway, RunOriginSdk),
	} {
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	limit, offset := normalizePagination(params.Limit, params.Offset)
	list, err := reads.ListRuns(r.Context(), journal.RunFilter{
		ProjectID: projectID, Status: (*journal.RunStatus)(params.Status), Origin: (*journal.RunOrigin)(params.Origin),
		Name: params.Name, CreatedFrom: params.CreatedFrom, Ended: params.Ended, Limit: int(limit), Offset: int(offset),
	})
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	out := RunList{Runs: make([]Run, len(list.Runs)), Total: list.Total}
	for i := range list.Runs {
		run := &list.Runs[i]
		out.Runs[i] = runToAPI(run)
		if params.MetadataOnly != nil && *params.MetadataOnly {
			out.Runs[i].Output, out.Runs[i].Launch, out.Runs[i].Overrides, out.Runs[i].ToolCatalogRef = nil, nil, nil, nil
		}
		steps := list.Steps[run.ID]
		out.Runs[i].StepCounts = &RunStepCounts{Total: steps.Total, Failed: steps.Failed, InDoubt: steps.InDoubt}
	}
	writeJSON(w, http.StatusOK, out)
}

// GetRun implements ServerInterface.
func (s *Server) GetRun(w http.ResponseWriter, r *http.Request, id RunId, _ GetRunParams) {
	reads, projectID, ok := s.journalReads(w, r)
	if !ok {
		return
	}
	detail, err := reads.GetRun(r.Context(), projectID, id)
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, runDetailToAPI(&detail))
}

// FinishRun implements ServerInterface.
func (s *Server) FinishRun(w http.ResponseWriter, r *http.Request, id RunId) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	var req struct {
		FinishRunRequest
		// Output keeps the digits of large numbers, which the generated field loses.
		Output json.RawMessage `json:"output"`
	}
	if !decodeEngineRequest(w, r, &req) {
		return
	}
	if err := enumParamError("status", &req.Status, FinishRunStatusCompleted, FinishRunStatusFailed); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	s.endRun(w, r, engine, projectID, id, &calls.RunEnd{
		Status: journal.RunStatus(req.Status), Output: req.Output, Error: req.Error,
	})
}

// CancelRun implements ServerInterface.
func (s *Server) CancelRun(w http.ResponseWriter, r *http.Request, id RunId) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	s.endRun(w, r, engine, projectID, id, &calls.RunEnd{Status: journal.RunStatusCancelled})
}

func (*Server) endRun(
	w http.ResponseWriter, r *http.Request, engine *supervisor.Supervisor, projectID, runID uuid.UUID, end *calls.RunEnd,
) {
	run, err := calls.EndRun(r.Context(), engine, projectID, runID, end)
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, runToAPI(&run))
}

// BeginCall implements ServerInterface.
func (s *Server) BeginCall(w http.ResponseWriter, r *http.Request, id RunId) {
	s.beginCall(w, r, func(
		ctx context.Context, engine *supervisor.Supervisor, projectID uuid.UUID, c *calls.Call,
	) (calls.Answer, error) {
		return calls.Begin(ctx, engine, projectID, id, c)
	})
}

// ResolveCall implements ServerInterface.
func (s *Server) ResolveCall(w http.ResponseWriter, r *http.Request) {
	s.beginCall(w, r, calls.Resolve)
}

func (s *Server) beginCall(
	w http.ResponseWriter, r *http.Request,
	begin func(context.Context, *supervisor.Supervisor, uuid.UUID, *calls.Call) (calls.Answer, error),
) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	var req struct {
		CallBeginRequest
		// Args keeps the digits of large numbers, which the generated field loses.
		Args json.RawMessage `json:"args"`
	}
	if !decodeEngineRequest(w, r, &req) {
		return
	}
	for _, err := range []error{
		enumParamError("kind", &req.Kind, CallKindMcp, CallKindTool, CallKindModel, CallKindStep),
		enumParamError("effect_hint", req.EffectHint, StepEffectRead, StepEffectWrite),
	} {
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}
	}
	answer, err := begin(r.Context(), engine, projectID, &calls.Call{
		ClientCallID: req.ClientCallId, ExecutorID: req.ExecutorId, PassID: req.PassId,
		Occurrence: int64(req.Occurrence), OccurrenceRunID: req.OccurrenceRunId, JSONRPCID: req.JsonrpcId,
		Kind: journal.StepKind(req.Kind), Server: req.Server, Tool: req.Tool, StepName: req.StepName, Args: req.Args,
		EffectHint: (*journal.StepEffect)(req.EffectHint), Trace: traceContextFromAPI(req.TraceContext),
	})
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, answerToAPI(&answer))
}

// CompleteCall implements ServerInterface.
func (s *Server) CompleteCall(w http.ResponseWriter, r *http.Request, id RunId, seq StepSeq) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	var req struct {
		CallCompleteRequest
		// Result keeps the digits of large numbers, which the generated field loses.
		Result json.RawMessage `json:"result"`
	}
	if !decodeEngineRequest(w, r, &req) {
		return
	}
	if req.Error != nil && string(req.Result) == "null" {
		req.Result = nil // a client that writes each field, also the one without a value
	}
	step, err := calls.Complete(r.Context(), engine, projectID, id, seq, &calls.Completion{
		ClientCallID: req.ClientCallId, Result: req.Result, IsError: req.IsError != nil && *req.IsError, Error: req.Error,
		OutcomeUnknown: req.OutcomeUnknown != nil && *req.OutcomeUnknown, Undelivered: req.Undelivered,
	})
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, stepToAPI(&step))
}

// AbandonCall implements ServerInterface.
func (s *Server) AbandonCall(w http.ResponseWriter, r *http.Request, id RunId, seq StepSeq) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	var req CallAbandonRequest
	if !decodeJSONRequest(w, r, &req) {
		return
	}
	step, err := calls.Abandon(r.Context(), engine, projectID, id, seq, req.ClientCallId)
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, stepToAPI(&step))
}

// WithdrawCall implements ServerInterface.
func (s *Server) WithdrawCall(w http.ResponseWriter, r *http.Request) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	var req CallWithdrawRequest
	if !decodeJSONRequest(w, r, &req) {
		return
	}
	if err := calls.Withdraw(r.Context(), engine, projectID, req.ExecutorId, req.ClientCallId); err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PutRunToolCatalog implements ServerInterface.
func (s *Server) PutRunToolCatalog(w http.ResponseWriter, r *http.Request, id RunId, server ServerName) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	var catalog json.RawMessage
	if !decodeEngineRequest(w, r, &catalog) {
		return
	}
	if err := calls.PutToolCatalog(r.Context(), engine, projectID, id, server, catalog); err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GetRunToolCatalog implements ServerInterface.
func (s *Server) GetRunToolCatalog(
	w http.ResponseWriter, r *http.Request, id RunId, server ServerName, params GetRunToolCatalogParams,
) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	catalog, err := calls.ToolCatalog(r.Context(), engine, projectID, id, server, params.Replay != nil && *params.Replay)
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(catalog)
}

// GetPayload implements ServerInterface.
func (s *Server) GetPayload(w http.ResponseWriter, r *http.Request, hash string) {
	engine, ok := s.engineV2(w)
	if !ok {
		return
	}
	reads, err := engine.Journal(r.Context())
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	payload, err := reads.Payload(r.Context(), hash)
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	// The stored bytes, as their hash names them: an encoder could write them differently.
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(payload)
}
