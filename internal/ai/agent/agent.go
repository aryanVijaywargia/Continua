// Package agent answers questions about the recorded traces of a project. A run is the
// work on one user message: model turns and read-only tool calls until the model answers
// or a limit of the run ends. The trace copilot and Investigate use the same loop.
//
// Every event of a run is one row of ai_steps, stored before a client sees it, so a
// client that connects again reads the rows after the last seq it has (Runner.Watch).
// A slow client never holds up a run.
package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/ai"
	"github.com/aryanvijaywargia/continua/internal/ai/redact"
	"github.com/aryanvijaywargia/continua/internal/ingest"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/tools"
)

// The modes of a run. Fast runs on the fast model, when one is configured.
const (
	ModeFast = "fast"
	ModePro  = "pro"
)

// The statuses of a run (store.AIRun).
const (
	statusRunning     = "running"
	statusDone        = "done"
	statusFailed      = "failed"
	statusCancelled   = "cancelled"
	statusInterrupted = "interrupted"
	statusBudget      = "budget"
)

const (
	// maxActive is the number of runs that a server works on at the same time.
	maxActive = 2
	// maxMessage bounds a user message, in bytes.
	maxMessage = 32 << 10
	// maxTitle bounds the title that a thread gets from its first message, in runes.
	maxTitle = 80
)

var (
	// ErrInvalidRequest is a request that a run cannot start from.
	ErrInvalidRequest = errors.New("invalid request")
	// ErrRunActive reports that the thread has a run already.
	ErrRunActive = errors.New("a run of this thread is active: wait for it or cancel it")
	// ErrTooManyRuns reports that the server is at its limit of active runs.
	ErrTooManyRuns = fmt.Errorf("the server works on %d runs already: wait for one or cancel it", maxActive)
	// ErrNeedsTools reports a run that the configured model cannot do without tool calls.
	ErrNeedsTools = errors.New("the model does not call tools, so it can only answer in fast mode about an open trace or session")
	// ErrStopping reports that the server is shutting down.
	ErrStopping = errors.New("the server is stopping")

	errCancelled = errors.New("the run was cancelled")
)

// Models gives out the configured model. *ai.Service implements it.
type Models interface {
	Model(ctx context.Context, projectID uuid.UUID, fast bool) (ai.Model, error)
	Recheck(ctx context.Context, projectID uuid.UUID, model *ai.Model) error
}

// limits bound the work of one run.
type limits struct {
	// Turns counts the model turns before the last one, which has no tools.
	Turns       int   `json:"turns"`
	ToolCalls   int64 `json:"tool_calls"`
	InputTokens int64 `json:"input_tokens"`
	// Seconds is the time after which the run starts its last turn.
	Seconds int64 `json:"seconds"`
}

func defaultLimits() map[string]limits {
	return map[string]limits{
		ModeFast: {Turns: 4, ToolCalls: 6, InputTokens: 60_000, Seconds: 60},
		ModePro:  {Turns: 25, ToolCalls: 60, InputTokens: 400_000, Seconds: 600},
	}
}

// Focus is what the user looks at. Its data goes into the first turn.
type Focus struct {
	TraceID uuid.UUID
	// SpanID is the span_id of the selected span of the trace.
	SpanID    string
	SessionID uuid.UUID
	// RunID is an engine run.
	RunID uuid.UUID
}

// Request is one user message.
type Request struct {
	Message string
	// Mode is ModeFast or ModePro.
	Mode  string
	Focus Focus
	// Filters limits what the searches and counts of the run find.
	Filters tools.TraceFilter
}

// Runner starts runs and keeps the active ones. Build it with NewRunner, which starts
// nothing.
type Runner struct {
	store  store.Store
	models Models
	// router serves the tool calls (tools.NewDispatcher).
	router http.Handler
	// ingest stores the traces of the runs.
	ingest *ingest.Service
	limits map[string]limits
	// toolTimeout bounds one tool call, and grace is the time that a run has for its last
	// turn after limits.Seconds.
	toolTimeout time.Duration
	grace       time.Duration

	mu       sync.Mutex
	active   map[uuid.UUID]*run
	stopping bool
	wg       sync.WaitGroup
	// traces is the context of the writes of the traces of the runs. Stop ends it after
	// traceStopWait, so a slow store does not hold the server's stop.
	traces     context.Context
	stopTraces context.CancelFunc

	recoverMu sync.Mutex
	// recovered are the projects whose runs of an earlier server process are interrupted.
	recovered map[uuid.UUID]bool
}

// NewRunner returns a Runner. router is the API without auth, which the tools call
// in-process (api.NewInProcessRouter).
func NewRunner(s store.Store, models Models, router http.Handler, ingestService *ingest.Service) *Runner {
	traces, stopTraces := context.WithCancel(context.Background())
	return &Runner{
		traces:      traces,
		stopTraces:  stopTraces,
		store:       s,
		models:      models,
		router:      router,
		ingest:      ingestService,
		limits:      defaultLimits(),
		toolTimeout: 20 * time.Second, // A search gives up after 15 s, with advice for the model.
		grace:       45 * time.Second,
		active:      map[uuid.UUID]*run{},
		recovered:   map[uuid.UUID]bool{},
	}
}

// Recover marks the project's runs that an earlier server process left running as
// interrupted. It does so once, so call it before every other use of a project's threads.
// An interrupted run never resumes by itself.
func (r *Runner) Recover(ctx context.Context, projectID uuid.UUID) error {
	r.recoverMu.Lock()
	defer r.recoverMu.Unlock()
	if r.recovered[projectID] {
		return nil
	}
	finish := encode(details{Status: statusInterrupted})
	if err := r.store.InterruptAIRuns(ctx, store.BoundScope(projectID), time.Now().UTC(), finish); err != nil {
		return fmt.Errorf("interrupt the runs of an earlier server: %w", err)
	}
	r.recovered[projectID] = true
	return nil
}

// Start stores a new run on req in the thread and works on it in the background. The run
// goes on when ctx ends.
func (r *Runner) Start(ctx context.Context, projectID, threadID uuid.UUID, req *Request) (store.AIRun, error) {
	budget, ok := r.limits[req.Mode]
	if !ok {
		return store.AIRun{}, fmt.Errorf("%w: mode %q: want %s or %s", ErrInvalidRequest, req.Mode, ModeFast, ModePro)
	}
	question := validText(req.Message)
	if strings.TrimSpace(question) == "" || len(question) > maxMessage {
		return store.AIRun{}, fmt.Errorf("%w: the message must have 1 to %d bytes of text", ErrInvalidRequest, maxMessage)
	}
	thread, err := r.store.GetAIThread(ctx, store.BoundScope(projectID), threadID)
	if err != nil {
		return store.AIRun{}, fmt.Errorf("read the thread: %w", err)
	}
	focus, err := focusOf(&thread, req.Focus)
	if err != nil {
		return store.AIRun{}, err
	}
	model, err := r.models.Model(ctx, projectID, req.Mode == ModeFast)
	if err != nil {
		return store.AIRun{}, err
	}
	caps := model.Capabilities()
	if !caps.Tools && (req.Mode == ModePro || !focus.hasEntity()) {
		return store.AIRun{}, ErrNeedsTools
	}
	if over, err := ai.OverDailyCap(ctx, r.store, model.DailyTokenCap, 1); err != nil {
		return store.AIRun{}, err
	} else if over {
		return store.AIRun{}, ai.ErrDailyCap
	}

	id, err := uuid.NewV7()
	if err != nil {
		return store.AIRun{}, fmt.Errorf("new run id: %w", err)
	}
	job := &run{
		store:               r.store,
		models:              r.models,
		model:               model,
		router:              r.router,
		toolTimeout:         r.toolTimeout,
		projectID:           projectID,
		thread:              thread,
		question:            question,
		focus:               focus,
		filters:             req.Filters,
		limits:              budget,
		ledger:              newLedger(),
		prompt:              promptFor(caps, focus, model.Semantic),
		tokensPerByte:       1.0 / bytesPerToken,
		resultTokensPerByte: 1.0 / denseBytesPerToken,
		past:                map[string]pastCall{},
		changed:             make(chan struct{}),
		done:                make(chan struct{}),
		record: store.AIRun{
			ID: id, ThreadID: threadID, Mode: req.Mode, Status: statusRunning,
			Provider: model.ProviderName, Model: model.Name, StartedAt: time.Now().UTC(),
		},
	}
	if model.Redact {
		job.redactor = redact.New()
	}
	if model.TraceRuns {
		job.trace = &runTrace{}
	}
	// The run has the server's lifetime, not the request's.
	runCtx, cancel := context.WithCancelCause(context.Background())
	job.cancel = cancel
	if err := r.admit(job); err != nil {
		cancel(nil)
		return store.AIRun{}, err
	}
	started := job.record
	if err := job.create(ctx); err != nil {
		cancel(nil)
		r.release(job)
		r.wg.Done()
		return store.AIRun{}, fmt.Errorf("store the run: %w", err)
	}
	go func() {
		defer r.wg.Done()
		// Nobody waits for the trace: the run has ended by then.
		defer r.storeTrace(job)
		defer r.release(job)
		defer cancel(nil)
		timed, stop := context.WithTimeout(runCtx, time.Duration(budget.Seconds)*time.Second+r.grace)
		defer stop()
		job.execute(timed)
	}()
	return started, nil
}

// hasEntity reports whether the focus puts data into the first turn.
func (f *Focus) hasEntity() bool {
	return f.TraceID != uuid.Nil || f.SessionID != uuid.Nil || f.RunID != uuid.Nil
}

// focusOf returns focus, with the entity of the thread's scope when the user names none.
func focusOf(thread *store.AIThread, focus Focus) (Focus, error) {
	if focus.SpanID != "" && focus.TraceID == uuid.Nil {
		return Focus{}, fmt.Errorf("%w: a span_id needs its trace_id", ErrInvalidRequest)
	}
	if focus.hasEntity() || thread.ScopeKind == ScopeProject {
		return focus, nil
	}
	id, err := uuid.Parse(thread.ScopeID)
	if err != nil {
		return Focus{}, fmt.Errorf("the scope of the thread: %w", err)
	}
	switch thread.ScopeKind {
	case ScopeTrace:
		focus.TraceID = id
	case ScopeSession:
		focus.SessionID = id
	case ScopeRun:
		focus.RunID = id
	}
	return focus, nil
}

// admit makes job active when the limits on active runs allow it.
func (r *Runner) admit(job *run) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping {
		return ErrStopping
	}
	if r.activeIn(job.record.ThreadID) != nil {
		return ErrRunActive
	}
	if len(r.active) >= maxActive {
		return ErrTooManyRuns
	}
	r.active[job.record.ID] = job
	r.wg.Add(1)
	return nil
}

// activeIn returns the active run of the thread, or nil. r.mu is held.
func (r *Runner) activeIn(threadID uuid.UUID) *run {
	for _, job := range r.active {
		if job.record.ThreadID == threadID {
			return job
		}
	}
	return nil
}

// release ends the active life of job, after its last step is stored.
func (r *Runner) release(job *run) {
	r.mu.Lock()
	delete(r.active, job.record.ID)
	r.mu.Unlock()
	job.notify()
	close(job.done)
}

// Watch returns a channel that closes when the run stores its next step or ends, and
// reports whether the run is active. Take the channel, then read the steps, then wait:
// so no step is missed. A run that is not active has all its steps stored.
func (r *Runner) Watch(runID uuid.UUID) (<-chan struct{}, bool) {
	// release drops the run under the same lock before it closes the channel, so the
	// channel of a run found here always closes.
	r.mu.Lock()
	defer r.mu.Unlock()
	job := r.active[runID]
	if job == nil {
		return nil, false
	}
	return job.next(), true
}

// Cancel stops the run, when it is active, and returns it as stored after its end.
func (r *Runner) Cancel(ctx context.Context, projectID, runID uuid.UUID) (store.AIRun, error) {
	// An active run comes first: the store has none when the thread went with a trace.
	r.mu.Lock()
	job := r.active[runID]
	r.mu.Unlock()
	if err := cancelRun(ctx, projectID, job); err != nil {
		return store.AIRun{}, err
	}
	run, err := r.store.GetAIRun(ctx, store.BoundScope(projectID), runID)
	if err != nil {
		return store.AIRun{}, fmt.Errorf("read the run: %w", err)
	}
	return run, nil
}

// DeleteThread deletes the thread with its runs. It cancels an active one first.
func (r *Runner) DeleteThread(ctx context.Context, projectID, threadID uuid.UUID) error {
	r.mu.Lock()
	job := r.activeIn(threadID)
	r.mu.Unlock()
	if err := cancelRun(ctx, projectID, job); err != nil {
		return err
	}
	if err := r.store.DeleteAIThread(ctx, store.BoundScope(projectID), threadID); err != nil {
		return fmt.Errorf("delete the thread: %w", err)
	}
	return nil
}

// cancelRun cancels job, when it is a run of the project, and waits for its end. A nil job
// is no active run.
func cancelRun(ctx context.Context, projectID uuid.UUID, job *run) error {
	if job == nil || job.projectID != projectID {
		return nil
	}
	job.cancel(errCancelled)
	select {
	case <-job.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stop ends every active run as interrupted and waits for them. No run starts after it.
func (r *Runner) Stop() {
	r.mu.Lock()
	r.stopping = true
	for _, job := range r.active {
		job.cancel(ErrStopping)
	}
	r.mu.Unlock()
	late := time.AfterFunc(traceStopWait, r.stopTraces)
	defer late.Stop()
	r.wg.Wait()
}

// validText replaces what ingest refuses in a text: the NUL character and invalid UTF-8.
func validText(text string) string {
	return strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", "\uFFFD"), "\uFFFD")
}

// titleOf returns the first line of message as the title of a thread.
func titleOf(message string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(message), "\n")
	runes := []rune(line)
	if len(runes) <= maxTitle {
		return line
	}
	return strings.TrimSpace(string(runes[:maxTitle-1])) + "…"
}
