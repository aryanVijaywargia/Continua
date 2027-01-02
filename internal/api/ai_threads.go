package api

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/ai/agent"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/tools"
)

// StopAI ends the active AI runs, and so their event streams, and the work on the semantic
// index, before the HTTP server shuts down. None starts after it.
func (s *Server) StopAI() {
	if s.aiRunner != nil {
		s.aiRunner().Stop()
	}
	if s.semanticIndex != nil {
		s.semanticIndex().Stop()
	}
}

// aiRunnerFor returns the runner and the project of the request. The first request of a
// project also marks the runs of an earlier server process as interrupted.
func (s *Server) aiRunnerFor(w http.ResponseWriter, r *http.Request) (*agent.Runner, uuid.UUID, bool) {
	projectID, ok := requestProjectID(w, r)
	if !ok {
		return nil, uuid.Nil, false
	}
	runner := s.aiRunner()
	if err := runner.Recover(r.Context(), projectID); err != nil {
		writeAIError(w, r, err)
		return nil, uuid.Nil, false
	}
	return runner, projectID, true
}

// ListAIThreads implements ServerInterface.
func (s *Server) ListAIThreads(w http.ResponseWriter, r *http.Request, params ListAIThreadsParams) {
	if err := enumParamError("scope_kind", params.ScopeKind,
		AIScopeKindProject, AIScopeKindTrace, AIScopeKindSession, AIScopeKindRun); err != nil {
		writeParamError(w, r, err)
		return
	}
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}
	var filter store.AIThreadFilter
	if params.ScopeKind != nil {
		filter.ScopeKind = string(*params.ScopeKind)
	}
	if params.ScopeId != nil {
		filter.ScopeID = params.ScopeId.String()
	}
	limit, offset := normalizePagination(params.Limit, params.Offset)
	threads, err := s.store.ListAIThreads(r.Context(), scope, filter, limit, offset)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	list := AIThreadList{Threads: make([]AIThread, len(threads))}
	for i := range threads {
		list.Threads[i] = apiAIThread(&threads[i])
	}
	writeJSON(w, http.StatusOK, list)
}

// CreateAIThread implements ServerInterface.
func (s *Server) CreateAIThread(w http.ResponseWriter, r *http.Request, _ CreateAIThreadParams) {
	runner, projectID, ok := s.aiRunnerFor(w, r)
	if !ok {
		return
	}
	var body AIThreadCreate
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	var scopeID uuid.UUID
	if body.ScopeId != nil {
		scopeID = *body.ScopeId
	}
	var title string
	if body.Title != nil {
		title = *body.Title
	}
	thread, err := runner.CreateThread(r.Context(), projectID, string(body.ScopeKind), scopeID, title)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, apiAIThread(&thread))
}

// GetAIThread implements ServerInterface.
func (s *Server) GetAIThread(w http.ResponseWriter, r *http.Request, id AIThreadId, _ GetAIThreadParams) {
	_, projectID, ok := s.aiRunnerFor(w, r)
	if !ok {
		return
	}
	thread, err := s.store.GetAIThread(r.Context(), store.BoundScope(projectID), id)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	// The runs come before their steps: a client follows each run that is still active
	// here, so it misses no later step.
	runs, err := s.store.ListAIRuns(r.Context(), id)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	steps, err := s.store.ListAIThreadSteps(r.Context(), id)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	events := make(map[uuid.UUID][]AIRunEvent, len(runs))
	for i := range steps {
		event, err := apiAIRunEvent(projectID, &steps[i])
		if err != nil {
			writeAIError(w, r, err)
			return
		}
		events[event.RunId] = append(events[event.RunId], event)
	}
	detail := AIThreadDetail{Thread: apiAIThread(&thread), Runs: make([]AIThreadRun, len(runs))}
	for i := range runs {
		detail.Runs[i] = AIThreadRun{Run: apiAIRun(&runs[i]), Events: append([]AIRunEvent{}, events[runs[i].ID]...)}
	}
	writeJSON(w, http.StatusOK, detail)
}

// DeleteAIThread implements ServerInterface.
func (s *Server) DeleteAIThread(w http.ResponseWriter, r *http.Request, id AIThreadId, _ DeleteAIThreadParams) {
	runner, projectID, ok := s.aiRunnerFor(w, r)
	if !ok {
		return
	}
	if err := runner.DeleteThread(r.Context(), projectID, id); err != nil {
		writeAIError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// StartAIRun implements ServerInterface.
func (s *Server) StartAIRun(w http.ResponseWriter, r *http.Request, id AIThreadId, _ StartAIRunParams) {
	runner, projectID, ok := s.aiRunnerFor(w, r)
	if !ok {
		return
	}
	var body AIRunRequest
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	req := agent.Request{Message: body.Message, Mode: string(body.Mode)}
	if looksAt := body.Context; looksAt != nil {
		if looksAt.TraceId != nil {
			req.Focus.TraceID = *looksAt.TraceId
		}
		if looksAt.SpanId != nil {
			req.Focus.SpanID = *looksAt.SpanId
		}
		if looksAt.SessionId != nil {
			req.Focus.SessionID = *looksAt.SessionId
		}
		if looksAt.RunId != nil {
			req.Focus.RunID = *looksAt.RunId
		}
	}
	if filters := body.Filters; filters != nil {
		if err := enumParamError("filters.status", filters.Status, AIRunFiltersStatusRunning, AIRunFiltersStatusCompleted, AIRunFiltersStatusFailed); err != nil {
			writeParamError(w, r, err)
			return
		}
		if filters.StartTimeFrom != nil {
			req.Filters.StartTimeFrom = *filters.StartTimeFrom
		}
		if filters.Status != nil {
			req.Filters.Status = string(*filters.Status)
		}
		req.Filters.EngineOnly = filters.EngineOnly != nil && *filters.EngineOnly
	}
	run, err := runner.Start(r.Context(), projectID, id, &req)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	s.streamAIRun(w, r, projectID, run.ID, 0)
}

// StreamAIRunEvents implements ServerInterface.
func (s *Server) StreamAIRunEvents(w http.ResponseWriter, r *http.Request, id AIRunId, params StreamAIRunEventsParams) {
	_, projectID, ok := s.aiRunnerFor(w, r)
	if !ok {
		return
	}
	if _, err := s.store.GetAIRun(r.Context(), store.BoundScope(projectID), id); err != nil {
		writeAIError(w, r, err)
		return
	}
	var after int64
	if params.After != nil {
		after = *params.After
	}
	s.streamAIRun(w, r, projectID, id, after)
}

// GetAIStepResult implements ServerInterface.
func (s *Server) GetAIStepResult(w http.ResponseWriter, r *http.Request, id AIRunId, seq StepSeq, _ GetAIStepResultParams) {
	scope, ok := scopeFromRequest(w, r)
	if !ok {
		return
	}
	result, err := s.store.GetAIStepResult(r.Context(), scope, id, seq)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, AIStepResult{Result: result})
}

// CancelAIRun implements ServerInterface.
func (s *Server) CancelAIRun(w http.ResponseWriter, r *http.Request, id AIRunId, _ CancelAIRunParams) {
	runner, projectID, ok := s.aiRunnerFor(w, r)
	if !ok {
		return
	}
	run, err := runner.Cancel(r.Context(), projectID, id)
	if err != nil {
		writeAIError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, apiAIRun(&run))
}

func apiAIThread(thread *store.AIThread) AIThread {
	out := AIThread{
		Id: thread.ID, ScopeKind: AIScopeKind(thread.ScopeKind), Title: thread.Title,
		CreatedAt: thread.CreatedAt, UpdatedAt: thread.UpdatedAt,
	}
	if thread.ScopeID != "" {
		out.ScopeId = &thread.ScopeID
	}
	return out
}

func apiAIRun(run *store.AIRun) AIRun {
	out := AIRun{
		Id: run.ID, ThreadId: run.ThreadID, Mode: AIRunMode(run.Mode), Status: AIRunStatus(run.Status),
		Provider: run.Provider, Model: run.Model,
		Usage: AIRunUsage{
			InputTokens: run.InputTokens, OutputTokens: run.OutputTokens, ToolCalls: run.ToolCalls,
			BadCitations: run.BadCitations, EgressBytes: run.EgressBytes,
		},
		StartedAt: run.StartedAt, FinishedAt: run.FinishedAt,
	}
	if run.Error != "" {
		out.Error = &run.Error
	}
	return out
}

// aiEventTypes maps the kind of a stored step to the type of its event.
var aiEventTypes = map[string]AIRunEventType{
	agent.KindUser:      AIRunEventTypeRunStarted,
	agent.KindPlan:      AIRunEventTypePlan,
	agent.KindToolStart: AIRunEventTypeToolStarted,
	agent.KindTool:      AIRunEventTypeToolFinished,
	agent.KindEvidence:  AIRunEventTypeEvidence,
	agent.KindText:      AIRunEventTypeTextDelta,
	agent.KindUsage:     AIRunEventTypeUsage,
	agent.KindError:     AIRunEventTypeError,
	agent.KindFinish:    AIRunEventTypeRunFinished,
}

// apiAIRunEvent returns the event that a stored step is. The step's Data holds the fields
// without a column under the names of the AIRunEvent schema.
func apiAIRunEvent(projectID uuid.UUID, step *store.AIStep) (AIRunEvent, error) {
	var event AIRunEvent
	if step.Data != nil {
		if err := json.Unmarshal(step.Data, &event); err != nil {
			return AIRunEvent{}, fmt.Errorf("decode the data of AI step %d: %w", step.Seq, err)
		}
	}
	event.Seq, event.RunId, event.Type, event.CreatedAt = step.Seq, step.RunID, aiEventTypes[step.Kind], step.CreatedAt
	event.DurationMs = step.DurationMS
	if step.Summary != "" {
		event.Text = &step.Summary
	}
	if step.Tool != "" {
		event.Tool = &step.Tool
	}
	if step.Args != nil {
		if err := json.Unmarshal(step.Args, &event.Args); err != nil {
			return AIRunEvent{}, fmt.Errorf("decode the arguments of AI step %d: %w", step.Seq, err)
		}
	}
	if step.EntityIDs != nil {
		var refs []tools.Ref
		if err := json.Unmarshal(step.EntityIDs, &refs); err != nil {
			return AIRunEvent{}, fmt.Errorf("decode the entities of AI step %d: %w", step.Seq, err)
		}
		entities := make([]AIEntity, len(refs))
		for i := range refs {
			ref := &refs[i]
			entities[i] = AIEntity{Kind: AIEntityKind(ref.Kind), Id: ref.ID, Url: ref.URL(projectID)}
			if ref.TraceID != "" {
				entities[i].TraceId = &ref.TraceID
			}
			if ref.Name != "" {
				entities[i].Name = &ref.Name
			}
			if ref.Status != "" {
				entities[i].Status = &ref.Status
			}
		}
		event.Entities = &entities
	}
	return event, nil
}
