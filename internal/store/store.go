package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

// ErrNotFound reports that the record a read or write names does not exist, or is not
// in the scope or project the call names.
var ErrNotFound = errors.New("store: record not found")

// Store is the platform's database. The API handlers, ingest and the maintenance timer
// use only this interface; internal/store/pg implements it on Postgres.
type Store interface {
	GetProject(ctx context.Context, id uuid.UUID) (Project, error)
	// GetProjectByName fails with ErrNotFound when no project has the name.
	GetProjectByName(ctx context.Context, name string) (Project, error)
	// GetOrCreateProjectByName returns the project named name, and creates it when no
	// project has that name. Concurrent calls for one new name create one project.
	GetOrCreateProjectByName(ctx context.Context, name string) (Project, error)
	// ListProjects returns projects, newest first.
	ListProjects(ctx context.Context, limit, offset int32) ([]Project, error)
	// CreateProject fails with ErrProjectNameTaken when another project has the name.
	CreateProject(ctx context.Context, name string) (Project, error)
	// UpdateProject renames a project. It fails with ErrNotFound when no project has
	// the id, and with ErrProjectNameTaken when another project has the name.
	UpdateProject(ctx context.Context, id uuid.UUID, name string) (Project, error)
	// DeleteProject deletes a project and everything in it. It fails with ErrNotFound
	// when no project has the id. After another error, a part of the project's rows can be
	// gone; another call deletes the rest.
	DeleteProject(ctx context.Context, id uuid.UUID) error

	GetTrace(ctx context.Context, scope Scope, id uuid.UUID) (TraceRead, error)
	ListTraces(ctx context.Context, scope Scope, limit, offset int32, sortDir SortDirection) ([]TraceRead, error)
	CountTraces(ctx context.Context, scope Scope) (int64, error)
	ListTracesBySession(
		ctx context.Context, scope Scope, sessionID uuid.UUID, limit, offset int32, sortDir SortDirection,
	) ([]TraceRead, error)
	CountTracesBySession(ctx context.Context, scope Scope, sessionID uuid.UUID) (int64, error)
	// ListTracesFiltered returns the traces that match filter, and their total. It fails
	// as filter.Validate does.
	ListTracesFiltered(ctx context.Context, filter TraceFilter) (TraceSearchResult, error)
	// SearchSpans returns the spans that match search, best match first. It fails as
	// search.Validate does.
	SearchSpans(ctx context.Context, search SpanSearch) ([]SpanMatch, error)
	// SearchesPlainWords reports that ListTracesFiltered and SearchSpans match the words of a text as
	// punctuation, symbols and spaces split it. Postgres has its own words and stems.
	SearchesPlainWords() bool
	// Aggregate returns at most a.Limit groups of a, in the order of a.OrderBy. It fails as
	// a.Validate does.
	Aggregate(ctx context.Context, a *Aggregation) ([]AggregateGroup, error)

	// ListSpanSummariesByTrace returns the spans of a trace without their payloads.
	ListSpanSummariesByTrace(ctx context.Context, scope Scope, traceID uuid.UUID) ([]SpanSummary, error)
	GetSpanPayload(ctx context.Context, scope Scope, traceID, spanID uuid.UUID) (SpanPayload, error)
	ListSpanEventsByTrace(ctx context.Context, scope Scope, traceID uuid.UUID) ([]SpanEvent, error)

	GetSessionWithTraceCount(ctx context.Context, scope Scope, id uuid.UUID) (SessionWithCount, error)
	// ListSessionsWithTraceCount returns sessions, newest first.
	ListSessionsWithTraceCount(ctx context.Context, scope Scope, limit, offset int32) ([]SessionWithCount, error)
	CountSessions(ctx context.Context, scope Scope) (int64, error)
	// ListSessionsFiltered returns the sessions that match filter, and their total.
	ListSessionsFiltered(ctx context.Context, filter SessionFilter) (SessionSearchResult, error)

	// The reads behind BuildSessionNarrative.
	GetSessionNarrativeSummary(ctx context.Context, projectID, sessionID uuid.UUID) (SessionNarrativeSummary, error)
	ListSessionNarrativeTraces(ctx context.Context, projectID, sessionID uuid.UUID, limit int32) ([]SessionNarrativeTrace, error)
	ListSessionNarrativeSemanticEvents(ctx context.Context, traceIDs []uuid.UUID) ([]SessionNarrativeSemanticEvent, error)

	// The reads behind BuildSessionComparison.
	GetSessionCompareTraces(
		ctx context.Context, projectID, sessionID, baselineTraceID, candidateTraceID uuid.UUID,
	) (SessionCompareTraces, error)
	CountSessionCompareRows(ctx context.Context, traceIDs []uuid.UUID) (spans, semanticEvents map[uuid.UUID]int, err error)
	ListSessionCompareSpans(ctx context.Context, traceIDs []uuid.UUID) ([]SessionCompareSpan, error)
	ListSessionCompareSemanticEvents(ctx context.Context, traceIDs []uuid.UUID) ([]SessionCompareSemanticEvent, error)

	// AISettings returns the stored AI settings (internal/ai), by key. API keys are
	// never among them.
	AISettings(ctx context.Context) (map[string]string, error)
	// PutAISettings stores each value under its key, in one write transaction. An empty
	// value deletes the key.
	PutAISettings(ctx context.Context, values map[string]string) error

	// CreateAIThread stores a new thread. A thread goes with its project, with the trace or
	// session that it is about, and with each one that its steps read (AIStep.SourceIDs).
	CreateAIThread(ctx context.Context, thread *AIThread) error
	// GetAIThread fails with ErrNotFound when the project has no such thread.
	GetAIThread(ctx context.Context, scope Scope, id uuid.UUID) (AIThread, error)
	// ListAIThreads returns the project's threads, the last used first.
	ListAIThreads(ctx context.Context, scope Scope, filter AIThreadFilter, limit, offset int32) ([]AIThread, error)
	// DeleteAIThread deletes the thread with its runs and steps. It fails with
	// ErrNotFound when the project has no such thread.
	DeleteAIThread(ctx context.Context, scope Scope, id uuid.UUID) error
	// CreateAIRun stores a new run with its first step, in one write transaction. The
	// thread becomes the last used one, and gets title when it has none. It fails with
	// ErrNotFound when the thread is gone.
	CreateAIRun(ctx context.Context, run *AIRun, title string, first *AIStep) error
	// GetAIRun fails with ErrNotFound when no thread of the project has the run.
	GetAIRun(ctx context.Context, scope Scope, id uuid.UUID) (AIRun, error)
	// ListAIRuns returns the runs of a thread, oldest first.
	ListAIRuns(ctx context.Context, threadID uuid.UUID) ([]AIRun, error)
	// SaveAIRun updates the status, counters and error of a running run, adds steps, and
	// adds usage to its day when it is not nil, in one write transaction. It fails with
	// ErrNotFound when the run is deleted or no longer running.
	SaveAIRun(ctx context.Context, run *AIRun, usage *AIUsage, steps ...AIStep) error
	// ListAIStepsAfter returns the first steps of the run with a seq over after, in
	// order and without results.
	ListAIStepsAfter(ctx context.Context, runID uuid.UUID, after int64, limit int32) ([]AIStep, error)
	// ListAIThreadSteps returns the steps of every run of the thread without results,
	// grouped by run and in order in each run.
	ListAIThreadSteps(ctx context.Context, threadID uuid.UUID) ([]AIStep, error)
	// GetAIStepResult returns the stored result of a tool call: the step with the seq in
	// the run. It fails with ErrNotFound when the project has no such step, or the step no
	// result.
	GetAIStepResult(ctx context.Context, scope Scope, runID uuid.UUID, seq int64) (json.RawMessage, error)
	// InterruptAIRuns sets each running run of the project to interrupted, with a last
	// step of kind finish that holds data.
	InterruptAIRuns(ctx context.Context, scope Scope, now time.Time, data json.RawMessage) error
	// AITokensOn returns the input and output tokens of every model on a UTC day.
	AITokensOn(ctx context.Context, day string) (int64, error)

	// WithTx runs fn in one write transaction. The writes commit when fn returns nil;
	// otherwise none of them do, and WithTx returns fn's error. When the database
	// aborts the transaction for a conflict with a concurrent one, the error is a
	// *ConflictError.
	WithTx(ctx context.Context, fn func(Tx) error) error

	// TryLock takes the lock that key names, across every process that uses the
	// database, unless another holder has it: then ok is false. The caller holds the
	// lock until it calls unlock. Calling unlock more than once is safe: only the
	// first call releases the lock.
	TryLock(ctx context.Context, key int64) (unlock func(), ok bool, err error)
}

// Tx is the write transaction that Store.WithTx passes to its function. These are the
// writes of the ingest path.
type Tx interface {
	// ClaimBatch claims batchKey for the project and stores payloadHash with the batch,
	// or returns the batch that already holds the key. A transaction that does not
	// commit leaves the key free.
	ClaimBatch(ctx context.Context, projectID uuid.UUID, batchKey, payloadHash string) (BatchClaim, error)
	// UpsertSessionContext finds or creates the session with externalID and stores the
	// context in params: a stored non-empty value stays, a missing one is filled, and
	// the metadata merges key by key.
	UpsertSessionContext(ctx context.Context, projectID uuid.UUID, externalID string, params SessionContextParams) (Session, error)
	GetSession(ctx context.Context, id uuid.UUID) (Session, error)
	// TraceSessionExternalIDs maps each of the external trace ids that is filed under a
	// session to that session's external id. It takes no lock.
	TraceSessionExternalIDs(ctx context.Context, projectID uuid.UUID, traceIDs []string) (map[string]string, error)
	// UpsertTrace inserts a trace or merges params into the stored one, and returns the
	// stored trace.
	UpsertTrace(ctx context.Context, params *UpsertTraceParams) (Trace, error)
	// LockTraceUUID returns the internal id of the trace with the external id, and
	// keeps other writers off the trace until the transaction ends. It fails with
	// ErrNotFound when the project has no such trace.
	LockTraceUUID(ctx context.Context, projectID uuid.UUID, traceID string) (uuid.UUID, error)
	// UpsertSpan inserts a span or merges params into the stored one.
	UpsertSpan(ctx context.Context, params *UpsertSpanParams) error
	// InsertSpanEvent stores an event and returns its id. It returns uuid.Nil when an
	// event with the same idempotency key is already stored.
	InsertSpanEvent(ctx context.Context, params *InsertSpanEventParams) (uuid.UUID, error)
	// RollupTrace recomputes a trace's totals from its spans.
	RollupTrace(ctx context.Context, traceID uuid.UUID) error
}

// ConflictError reports that the database aborted a write transaction for a conflict
// with a concurrent one, such as a deadlock. The transaction wrote nothing, so a new
// attempt can succeed. Code is the database's code for the conflict.
type ConflictError struct {
	Code string
	Err  error
}

func (e *ConflictError) Error() string { return e.Err.Error() }

func (e *ConflictError) Unwrap() error { return e.Err }
