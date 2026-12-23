package api

import (
	"net/http"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/engine/undo"
)

// The undo of an engine v2 run (#602). internal/engine/undo plans it; the handlers here read
// requests and write answers.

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
	writeUndoPlan(w, r, &plan, err)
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
		writeUndoPlan(w, r, &plan, err)
		return
	}
	acknowledged := req.AcknowledgeCannotUndo != nil && *req.AcknowledgeCannotUndo
	plan, err := undo.Start(r.Context(), engine, projectID, id, &sel, acknowledged)
	writeUndoPlan(w, r, &plan, err)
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
	writeUndoPlan(w, r, &plan, err)
}

func writeUndoPlan(w http.ResponseWriter, r *http.Request, plan *undo.Plan, err error) {
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	out := UndoPlan{RunId: plan.RunID, DryRun: plan.Preview, Items: make([]UndoPlanItem, len(plan.Items))}
	for i := range plan.Items {
		out.Items[i] = undoItemToAPI(&plan.Items[i])
	}
	if plan.NeedsCLI() {
		command := "continua engine undo --run " + plan.RunID.String()
		out.CliCommand = &command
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
	if item.Gate != nil {
		id := item.Gate.String()
		out.GateId = &id
	}
	return out
}
