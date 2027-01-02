package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
)

// The policy of engine v2 (#594). internal/engine/policy parses, evaluates and stores it; the
// handlers here read requests and write answers. The policy belongs to the workspace, not to a
// project.

// policyResponse is a Policy whose document keeps the digits of large numbers and the order of
// its keys, which the generated field loses.
type policyResponse struct {
	Policy
	Doc json.RawMessage `json:"doc"`
}

func policyToAPI(stored *journal.Policy) policyResponse {
	list := policy.Warnings(stored.Doc)
	warnings := make([]PolicyWarning, len(list))
	for i, w := range list {
		warnings[i] = PolicyWarning{Code: w.Code, Message: w.Message, Rule: stringPtr(w.Place)}
	}
	out := policyResponse{Policy: Policy{Version: stored.Version, Warnings: &warnings}, Doc: stored.Doc}
	if stored.Version > 0 {
		out.CreatedAt = &stored.CreatedAt
	}
	return out
}

// GetPolicy implements ServerInterface. It is a read, so it creates no engine table.
func (s *Server) GetPolicy(w http.ResponseWriter, r *http.Request) {
	reads, _, ok := s.journalReads(w, r)
	if !ok {
		return
	}
	active, err := policy.Active(r.Context(), reads)
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	writeVerbatimJSON(w, http.StatusOK, policyToAPI(&active))
}

// PutPolicy implements ServerInterface.
func (s *Server) PutPolicy(w http.ResponseWriter, r *http.Request) {
	engine, ok := s.engineV2(w)
	if !ok {
		return
	}
	var req struct {
		BaseVersion *int64          `json:"base_version"`
		Doc         json.RawMessage `json:"doc"`
	}
	if !decodeEngineRequest(w, r, &req) {
		return
	}
	if req.BaseVersion == nil || req.Doc == nil {
		writeError(w, http.StatusBadRequest, "invalid_request",
			"doc and base_version are required. base_version is the version of the policy that you read before, or 0")
		return
	}
	doc, err := policy.Parse(req.Doc)
	if err != nil {
		writeInvalidPolicy(w, err)
		return
	}
	stored, err := policy.Put(r.Context(), engine, *req.BaseVersion, doc)
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	writeVerbatimJSON(w, http.StatusOK, policyToAPI(&stored))
}

// writeInvalidPolicy answers with each problem that Parse found, so that a client can show it at
// its place.
func writeInvalidPolicy(w http.ResponseWriter, err error) {
	out := PolicyError{Code: "invalid_policy", Message: err.Error()}
	var invalid *policy.InvalidError
	if errors.As(err, &invalid) {
		out.Detail = &PolicyErrorDetail{Problems: make([]PolicyProblem, len(invalid.Problems))}
		for i, p := range invalid.Problems {
			out.Detail.Problems[i] = PolicyProblem{Place: p.Place, Message: p.Message}
		}
	}
	writeJSON(w, http.StatusBadRequest, out)
}

// TestPolicy implements ServerInterface.
func (s *Server) TestPolicy(w http.ResponseWriter, r *http.Request) {
	reads, _, ok := s.journalReads(w, r)
	if !ok {
		return
	}
	var req struct {
		PolicyTestRequest
		// Args keeps the digits of large numbers, which the generated field loses.
		Args json.RawMessage `json:"args"`
	}
	if !decodeEngineRequest(w, r, &req) {
		return
	}
	if req.Server == "" || req.Tool == "" || req.Args == nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "server, tool and args are required")
		return
	}
	active, err := policy.Active(r.Context(), reads)
	if err != nil {
		writeEngineV2Error(w, r, err)
		return
	}
	call := &policy.Call{
		Server: req.Server, Tool: req.Tool, Args: req.Args, ReadOnlyHint: req.ReadOnlyHint != nil && *req.ReadOnlyHint,
	}
	doc, err := policy.Load(active.Doc)
	var decision policy.Decision
	if err == nil {
		decision, err = doc.Evaluate(call)
	}
	if err != nil {
		writeEngineV2Error(w, r, fmt.Errorf("policy version %d: %w", active.Version, err))
		return
	}
	out := PolicyTestResponse{
		Verdict: PolicyVerdict(decision.Verdict), Effect: StepEffect(decision.Effect), PolicyVersion: active.Version,
	}
	if decision.Verdict == policy.VerdictRequireApproval {
		onTimeout := GateTimeoutAction(decision.OnTimeout)
		out.GateTimeout, out.OnTimeout = stringPtr(shortDuration(decision.GateTimeout)), &onTimeout
	}
	if decision.Rule != nil {
		out.Rule = &decision.Rule.Place
		if decision.Rule.Undo != nil {
			out.Undo = decision.Rule.Undo
		}
	}
	writeVerbatimJSON(w, http.StatusOK, out)
}

// shortDuration writes a duration as people write it in a policy: 24h, not 24h0m0s.
func shortDuration(d time.Duration) string {
	text := d.String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}
