package store

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// AIThread is one conversation of the AI features (internal/ai/agent).
type AIThread struct {
	ID        uuid.UUID
	ProjectID uuid.UUID
	// ScopeKind is what the thread is about: project, trace, session or run.
	ScopeKind string
	// ScopeID is the id of the trace, session or engine run; empty for a project.
	ScopeID   string
	Title     string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// AIThreadFilter selects threads. An empty field selects every value.
type AIThreadFilter struct {
	ScopeKind string
	ScopeID   string
}

// AIRun is the work on one user message of a thread.
type AIRun struct {
	ID       uuid.UUID
	ThreadID uuid.UUID
	// Mode is fast or pro.
	Mode string
	// Status is running, done, failed, cancelled, interrupted or budget.
	Status       string
	Provider     string
	Model        string
	InputTokens  int64
	OutputTokens int64
	ToolCalls    int64
	BadCitations int64
	EgressBytes  int64
	Error        string
	StartedAt    time.Time
	FinishedAt   *time.Time
}

// AIStep is one event of a run. Seq counts from 1 in the run.
type AIStep struct {
	RunID    uuid.UUID
	Seq      int64
	ThreadID uuid.UUID
	// Kind is user, plan, tool_start, tool, text, evidence, usage, error or finish.
	Kind string
	Tool string
	Args json.RawMessage
	// Result is the tool result as the model read it. The reads leave it out.
	Result    json.RawMessage
	Summary   string
	EntityIDs json.RawMessage
	// Data holds the fields of the event that have no column.
	Data       json.RawMessage
	DurationMS *int64
	CreatedAt  time.Time
	// SourceIDs are the traces and sessions whose data the step holds. The thread is
	// deleted with the first of them. The reads leave them out.
	SourceIDs []uuid.UUID
}

// AIUsage is the tokens that a model used on a UTC day, written as 2006-01-02.
type AIUsage struct {
	Day          string
	Provider     string
	Model        string
	InputTokens  int64
	OutputTokens int64
}
