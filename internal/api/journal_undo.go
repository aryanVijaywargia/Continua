package api

import (
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/engine/undo"
)

// The undo of an engine v2 run (#602, #603). internal/engine/undo plans it; the handlers here read
// requests and write answers.

// The waits of a poll (ExecutorPollRequest).
const (
	defaultPollWait = 25 * time.Second
	maxPollWaitMS   = 55_000
)

// PollExecutor implements ServerInterface.
func (s *Server) PollExecutor(w http.ResponseWriter, r *http.Request) {
	engine, ok := s.engineV2(w)
	if !ok {
		return
	}
	var req ExecutorPollRequest
	if !decodeJSONRequest(w, r, &req) {
		return
	}
	if req.ExecutorId == "" || len(req.Servers) == 0 {
		writeError(w, http.StatusBadRequest, "invalid_request", "executor_id and servers are required")
		return
	}
	wait := defaultPollWait
	if req.WaitMs != nil {
		if *req.WaitMs < 0 || *req.WaitMs > maxPollWaitMS {
			writeError(w, http.StatusBadRequest, "invalid_request", "wait_ms is between 0 and 55000")
			return
		}
		wait = time.Duration(*req.WaitMs) * time.Millisecond
	}
	work, err := undo.Poll(r.Context(), engine, req.ExecutorId, req.Servers, wait)
	switch {
	case err != nil:
		writeEngineV2Error(w, r, err)
	case work == nil:
		w.WriteHeader(http.StatusNoContent)
	default:
		st := &work.Step
		writeJSON(w, http.StatusOK, ExecutorWork{
			RunId: st.RunID, ProjectId: work.Run.ProjectID, Seq: st.Seq, ClientCallId: *st.ClientCallID,
			Server: *st.Server, Tool: *st.Tool, Args: work.Args, IdempotencyKey: work.IdempotencyKey(), Attempt: int32(st.Attempt),
		})
	}
}

// maxUndoSeqs and maxUndoNote bound what one request holds.
const (
	maxUndoSeqs = 10_000
	maxUndoNote = 4096
)

// GetUndoPlan implements ServerInterface. It is a read, so it creates no engine table.
func (s *Server) GetUndoPlan(w http.ResponseWriter, r *http.Request, id RunId, _ GetUndoPlanParams) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	plan, err := undo.Current(r.Context(), engine, projectID, id)
	s.writeUndoPlan(w, r, projectID, &plan, err)
}

// UndoRun implements ServerInterface.
func (s *Server) UndoRun(w http.ResponseWriter, r *http.Request, id RunId) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	var req UndoRequest
	if !decodeJSONRequest(w, r, &req) {
		return
	}
	sel := undo.Selection{From: req.FromSeq}
	if req.Seqs != nil {
		sel.Seqs = *req.Seqs
	}
	if len(sel.Seqs) > maxUndoSeqs {
		writeError(w, http.StatusBadRequest, "invalid_request", "seqs has at most 10000 steps. Give from_seq for more.")
		return
	}
	if req.DryRun != nil && *req.DryRun {
		plan, err := undo.Preview(r.Context(), engine, projectID, id, &sel)
		s.writeUndoPlan(w, r, projectID, &plan, err)
		return
	}
	acknowledged := req.AcknowledgeCannotUndo != nil && *req.AcknowledgeCannotUndo
	plan, err := undo.Start(r.Context(), engine, projectID, id, &sel, acknowledged)
	s.writeUndoPlan(w, r, projectID, &plan, err)
}

// MarkUndoDone implements ServerInterface.
func (s *Server) MarkUndoDone(w http.ResponseWriter, r *http.Request, id RunId, seq StepSeq) {
	engine, projectID, ok := s.engineV2Project(w, r)
	if !ok {
		return
	}
	var req UndoDoneRequest
	if !decodeJSONRequest(w, r, &req) {
		return
	}
	if req.Note != nil && utf8.RuneCountInString(*req.Note) > maxUndoNote {
		writeError(w, http.StatusBadRequest, "invalid_request", "note has at most 4096 characters")
		return
	}
	plan, err := undo.Settle(r.Context(), engine, projectID, id, seq, undo.Outcome(req.Outcome), req.Note)
	s.writeUndoPlan(w, r, projectID, &plan, err)
}

// undoCommand returns the command that runs the undo of the run in the shell of the user.
func undoCommand(project string, runID uuid.UUID) string {
	command := "continua engine undo --run " + runID.String()
	switch {
	case project == middleware.DefaultProjectName:
		return command
	case plainWord.MatchString(project):
		return command + " --project " + project
	}
	return command + " --project '" + strings.ReplaceAll(project, "'", `'\''`) + "'"
}

// plainWord is a text that a shell takes as it is.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

func (s *Server) writeUndoPlan(w http.ResponseWriter, r *http.Request, projectID uuid.UUID, plan *undo.Plan, err error) {
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	out := UndoPlan{RunId: plan.RunID, DryRun: plan.Preview, Items: make([]UndoPlanItem, len(plan.Items))}
	for i := range plan.Items {
		out.Items[i] = undoItemToAPI(&plan.Items[i])
	}
	if plan.NeedsCLI() {
		project, err := s.store.GetProject(r.Context(), projectID)
		if err != nil {
			writeEngineV2Error(w, r, err)
			return
		}
		out.CliCommand = stringPtr(undoCommand(project.Name, plan.RunID))
	}
	writeJSON(w, http.StatusOK, out)
}

func undoItemToAPI(item *undo.Item) UndoPlanItem {
	st := &item.Step
	out := UndoPlanItem{
		Seq: st.Seq, Server: st.Server, Tool: st.Tool, StepName: st.StepName, CompletionOrder: st.CompletionOrder,
		State: UndoItemState(item.State), UndoSpec: undoSpecToAPI(st.UndoSpec), ExecutorId: st.RanExecutorID,
		ExecutorLive: item.Live, BlocksPlan: &item.Blocks, Reason: stringPtr(item.Reason), Note: item.Note,
	}
	if item.State == undo.StateManual {
		out.Instruction = stringPtr(st.UndoSpec.Instruction)
	}
	if c := item.Compensation; c != nil {
		attempt := int32(c.Attempt)
		out.CompensationSeq, out.Attempt = &c.Seq, &attempt
	}
	if item.Upstream != nil {
		out.UpstreamExecutorId = &item.Upstream.ID
	}
	if item.Gate != nil {
		id := item.Gate.String()
		out.GateId = &id
	}
	return out
}
