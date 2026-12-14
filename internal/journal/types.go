package journal

import "encoding/json"

// Step statuses.
const (
	StatusAwaitingGate = "awaiting_gate"
	StatusRunning      = "running"
	StatusCompleted    = "completed"
	StatusFailed       = "failed"
	StatusInDoubt      = "in_doubt"
	StatusReplayed     = "replayed"
	StatusPending      = "pending"
	StatusSuperseded   = "superseded"
)

// Gate kinds, statuses and verdicts.
const (
	GateApproval   = "approval"
	GateDivergence = "divergence"
	GateInDoubt    = "in_doubt"

	GatePending  = "pending"
	GateApproved = "approved"
	GateRejected = "rejected"
	GateExpired  = "expired"
	GateConsumed = "consumed"

	VerdictApprove      = "approve"
	VerdictReject       = "reject"
	VerdictGoLive       = "go_live"
	VerdictUseRecorded  = "use_recorded"
	VerdictSupplyResult = "supply_result"
)

// Begin actions.
const (
	ActionExecute = "execute"
	ActionReplay  = "replay"
	ActionWait    = "wait"
	ActionDeny    = "deny"
)

// CreateRunRequest is the body of POST /v1/runs.
type CreateRunRequest struct {
	Name             string `json:"name"`
	Mode             string `json:"mode,omitempty"` // live (default) | replay
	SourceRunID      string `json:"source_run_id,omitempty"`
	ReplayThroughSeq *int64 `json:"replay_through_seq,omitempty"`
}

// Run is one engine run.
type Run struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	Mode             string  `json:"mode"`
	SourceRunID      *string `json:"source_run_id,omitempty"`
	ReplayThroughSeq *int64  `json:"replay_through_seq,omitempty"`
	ReplayReleased   bool    `json:"replay_released"`
	TraceID          string  `json:"trace_id"`
	CreatedAt        int64   `json:"created_at"`
	Steps            []Step  `json:"steps,omitempty"`
	Gates            []Gate  `json:"gates,omitempty"`
}

// Step is one journaled call.
type Step struct {
	RunID          string          `json:"run_id"`
	Seq            int64           `json:"seq"`
	StepKey        string          `json:"step_key"`
	Kind           string          `json:"kind"`
	Server         string          `json:"server"`
	Tool           string          `json:"tool"`
	ArgsHash       string          `json:"args_hash"`
	Effect         string          `json:"effect"`
	Status         string          `json:"status"`
	Input          json.RawMessage `json:"input"`
	Output         json.RawMessage `json:"output,omitempty"`
	IsError        bool            `json:"is_error"`
	Error          *string         `json:"error,omitempty"`
	ClientCallID   *string         `json:"client_call_id,omitempty"`
	ExecutorID     *string         `json:"executor_id,omitempty"`
	Attempt        int64           `json:"attempt"`
	GateID         *string         `json:"gate_id,omitempty"`
	SourceSeq      *int64          `json:"source_seq,omitempty"`
	CompletionOrd  *int64          `json:"completion_ord,omitempty"`
	CompensatesSeq *int64          `json:"compensates_seq,omitempty"`
	PlanPos        *int64          `json:"plan_pos,omitempty"`
	UndoState      string          `json:"undo_state"`
	UndoSpec       json.RawMessage `json:"undo_spec,omitempty"`
	SpanID         string          `json:"span_id"`
	StartedAt      int64           `json:"started_at"`
	EndedAt        *int64          `json:"ended_at,omitempty"`
}

// Gate is one approval, divergence or in-doubt decision point.
type Gate struct {
	ID             string          `json:"id"`
	Kind           string          `json:"kind"`
	RunID          string          `json:"run_id"`
	Seq            int64           `json:"seq"`
	Server         string          `json:"server"`
	Tool           string          `json:"tool"`
	ArgsHash       string          `json:"args_hash"`
	Candidates     json.RawMessage `json:"candidates,omitempty"`
	Status         string          `json:"status"`
	RequestedAt    int64           `json:"requested_at"`
	ExpiresAt      int64           `json:"expires_at"`
	DecisionID     *string         `json:"decision_id,omitempty"`
	Verdict        *string         `json:"verdict,omitempty"`
	CandidateSeq   *int64          `json:"candidate_seq,omitempty"`
	SuppliedOutput json.RawMessage `json:"supplied_output,omitempty"`
	Comment        *string         `json:"comment,omitempty"`
	DecidedAt      *int64          `json:"decided_at,omitempty"`
	ConsumedRunID  *string         `json:"consumed_run_id,omitempty"`
	ConsumedSeq    *int64          `json:"consumed_seq,omitempty"`
}

// BeginRequest is the body of POST /v1/runs/{id}/calls:begin. The caller counts
// Occurrence: the number of earlier calls with the same call key in its own pass over
// the run, plus one.
type BeginRequest struct {
	ClientCallID string          `json:"client_call_id"`
	ExecutorID   string          `json:"executor_id"`
	Server       string          `json:"server"`
	Tool         string          `json:"tool"`
	Args         json.RawMessage `json:"args"`
	Occurrence   int             `json:"occurrence"`
}

// BeginResponse tells the caller what to do with the call.
type BeginResponse struct {
	Seq     int64           `json:"seq"`
	StepKey string          `json:"step_key"`
	Action  string          `json:"action"`
	Result  json.RawMessage `json:"result,omitempty"`
	IsError bool            `json:"is_error,omitempty"`
	Reason  string          `json:"reason,omitempty"`
	Gate    *Gate           `json:"gate,omitempty"`
}

// CompleteRequest is the body of POST /v1/runs/{id}/calls/{seq}:complete.
type CompleteRequest struct {
	ClientCallID string          `json:"client_call_id"`
	Result       json.RawMessage `json:"result"`
	IsError      bool            `json:"is_error"`
}

// DecisionRequest is the body of POST /v1/gates/{id}/decision.
type DecisionRequest struct {
	DecisionID   string          `json:"decision_id"`
	Verdict      string          `json:"verdict"`
	Comment      string          `json:"comment,omitempty"`
	Result       json.RawMessage `json:"result,omitempty"`
	CandidateSeq *int64          `json:"candidate_seq,omitempty"`
}

// UndoRequest is the body of POST /v1/runs/{id}/undo.
type UndoRequest struct {
	FromSeq int64 `json:"from_seq"`
	DryRun  bool  `json:"dry_run"`
}

// UndoItem is one line of an undo plan, in the order the compensations run.
type UndoItem struct {
	Seq             int64  `json:"seq"`
	Tool            string `json:"tool"`
	CompletionOrd   int64  `json:"completion_ord"`
	State           string `json:"state"` // planned | queued | pending | running | completed | cannot_undo
	CompensationSeq *int64 `json:"compensation_seq,omitempty"`
}

// PollRequest is the body of POST /v1/executors/poll.
type PollRequest struct {
	ExecutorID string   `json:"executor_id"`
	Servers    []string `json:"servers"`
	WaitMS     int64    `json:"wait_ms"`
}

// Work is a compensation call for an executor to run upstream.
type Work struct {
	RunID          string          `json:"run_id"`
	Seq            int64           `json:"seq"`
	ClientCallID   string          `json:"client_call_id"`
	Server         string          `json:"server"`
	Tool           string          `json:"tool"`
	Args           json.RawMessage `json:"args"`
	IdempotencyKey string          `json:"idempotency_key"`
	Attempt        int64           `json:"attempt"`
}
