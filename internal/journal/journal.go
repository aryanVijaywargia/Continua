// Package journal is the engine v2 prototype's call journal (#579): runs, steps and
// gates in the platform SQLite file, written only by the continua server. Each step
// and its span commit in one transaction. This is throwaway prototype code: it proves
// or breaks the design in fable-design.md sections 2 to 6 before Epic 1 (#580).
package journal

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

//go:embed schema.sql
var schemaSQL string

// Errors the HTTP layer maps to status codes.
var (
	ErrNotFound   = errors.New("not found")
	ErrConflict   = errors.New("conflict")
	ErrBadRequest = errors.New("bad request")
)

// executorGrace is how long, after the server starts, an executor that ran a step has
// to attach again before its running steps count as in doubt.
const executorGrace = 3 * time.Second

// Service is the journal. Executors (shims) attach with a long-lived request; a step
// that is running when its executor's last attachment drops is in doubt (design 3.4).
type Service struct {
	store           *sqlite.Store
	projectID       uuid.UUID
	crashAfterBegin bool
	// ops feeds the group committer; nil when each call commits on its own.
	ops chan *txOp

	schemaMu sync.Mutex
	schemaOK bool

	mu       sync.Mutex
	policy   *Policy
	attached map[string]int
	gateWait map[string]chan struct{}
	work     chan struct{}
}

// New returns the journal on s, in the default project.
func New(s *sqlite.Store) (*Service, error) {
	project, err := s.GetOrCreateProjectByName(context.Background(), middleware.DefaultProjectName)
	if err != nil {
		return nil, fmt.Errorf("resolve the journal's project: %w", err)
	}
	svc := &Service{
		store:     s,
		projectID: project.ID,
		// A test hook (#579 P5): SIGKILL the server after a begin commits, before it answers.
		crashAfterBegin: os.Getenv("CONTINUA_JOURNAL_CRASH") == "after_begin_commit",
		attached:        map[string]int{},
		gateWait:        map[string]chan struct{}{},
		work:            make(chan struct{}),
	}
	// P8 measures both: CONTINUA_JOURNAL_GROUP_COMMIT=1 commits concurrent calls together.
	// The committer lives as long as the process.
	if os.Getenv("CONTINUA_JOURNAL_GROUP_COMMIT") == "1" {
		svc.ops = make(chan *txOp)
		go svc.committer()
	}
	return svc, nil
}

// jtx is one write transaction over the journal tables and the platform's spans.
type jtx struct {
	*sql.Tx
	st  store.Tx
	s   *Service
	now int64
}

func (s *Service) withTx(ctx context.Context, fn func(*jtx) error) error {
	if err := s.ensureSchema(ctx); err != nil {
		return err
	}
	if s.ops == nil {
		return s.store.WithEngineTx(ctx, func(tx *sql.Tx, st store.Tx) error {
			return fn(&jtx{Tx: tx, st: st, s: s, now: time.Now().UnixMicro()})
		})
	}
	op := &txOp{ctx: ctx, fn: fn, done: make(chan error, 1)}
	select {
	case s.ops <- op:
	case <-ctx.Done():
		return ctx.Err()
	}
	return <-op.done
}

// txOp is one caller's transaction body, waiting for the group committer.
type txOp struct {
	ctx  context.Context
	fn   func(*jtx) error
	done chan error
}

// maxGroup caps how many callers share one commit.
const maxGroup = 128

// committer runs the callers that queued while the previous commit ran in one write
// transaction, each inside its own savepoint, so the group pays for one commit and one
// fsync. A caller's error rolls back only its savepoint.
func (s *Service) committer() {
	for op := range s.ops {
		group := []*txOp{op}
	drain:
		for len(group) < maxGroup {
			select {
			case next := <-s.ops:
				group = append(group, next)
			default:
				break drain
			}
		}
		results := make([]error, len(group))
		err := s.store.WithEngineTx(context.Background(), func(tx *sql.Tx, st store.Tx) error {
			for i, op := range group {
				if results[i] = op.ctx.Err(); results[i] != nil {
					continue
				}
				if _, err := tx.Exec("SAVEPOINT op"); err != nil {
					return err
				}
				if results[i] = op.fn(&jtx{Tx: tx, st: st, s: s, now: time.Now().UnixMicro()}); results[i] != nil {
					if _, err := tx.Exec("ROLLBACK TO op"); err != nil {
						return err
					}
				}
				if _, err := tx.Exec("RELEASE op"); err != nil {
					return err
				}
			}
			return nil
		})
		for i, op := range group {
			if err != nil && results[i] == nil {
				results[i] = err
			}
			op.done <- results[i]
		}
	}
}

// ensureSchema creates the journal tables on first use.
func (s *Service) ensureSchema(ctx context.Context) error {
	s.schemaMu.Lock()
	defer s.schemaMu.Unlock()
	if s.schemaOK {
		return nil
	}
	err := s.store.WithEngineTx(ctx, func(tx *sql.Tx, _ store.Tx) error {
		_, err := tx.ExecContext(ctx, schemaSQL)
		return err
	})
	if err != nil {
		return fmt.Errorf("create the journal tables: %w", err)
	}
	s.schemaOK = true
	return nil
}

// CreateRun creates a run and its trace.
func (s *Service) CreateRun(ctx context.Context, req CreateRunRequest) (*Run, error) {
	if req.Mode == "" {
		req.Mode = "live"
	}
	if req.Name == "" || (req.Mode != "live" && req.Mode != "replay") || (req.Mode == "replay") != (req.SourceRunID != "") {
		return nil, fmt.Errorf("%w: a run needs a name, and a replay run a source run", ErrBadRequest)
	}
	run := &Run{ID: uuid.Must(uuid.NewV7()).String(), Name: req.Name, Mode: req.Mode, ReplayThroughSeq: req.ReplayThroughSeq}
	if req.SourceRunID != "" {
		run.SourceRunID = &req.SourceRunID
	}
	err := s.withTx(ctx, func(t *jtx) error {
		if run.SourceRunID != nil {
			if _, err := t.run(ctx, *run.SourceRunID); err != nil {
				return err
			}
		}
		start := time.UnixMicro(t.now)
		meta, err := json.Marshal(map[string]any{"engine": map[string]any{
			"run_id": run.ID, "mode": run.Mode, "source_run_id": run.SourceRunID,
		}})
		if err != nil {
			return err
		}
		trace, err := t.st.UpsertTrace(ctx, &store.UpsertTraceParams{
			ProjectID: s.projectID, TraceID: "engine-run-" + run.ID, Name: &run.Name,
			Status: "running", StartTime: &start, Metadata: meta,
		})
		if err != nil {
			return fmt.Errorf("create the run's trace: %w", err)
		}
		run.TraceID, run.CreatedAt = trace.ID.String(), t.now
		_, err = t.ExecContext(ctx, `INSERT INTO engine_runs
			(id, name, mode, source_run_id, replay_through_seq, trace_id, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			run.ID, run.Name, run.Mode, run.SourceRunID, run.ReplayThroughSeq, run.TraceID, run.CreatedAt)
		return err
	})
	if err != nil {
		return nil, err
	}
	return run, nil
}

// GetRun returns a run with its steps and gates.
func (s *Service) GetRun(ctx context.Context, id string) (*Run, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	db := s.store.ReadDB()
	run, err := scanRun(db.QueryRowContext(ctx, "SELECT "+runCols+" FROM engine_runs WHERE id = ?", id))
	if err != nil {
		return nil, err
	}
	if run.Steps, err = listSteps(ctx, db, "run_id = ? ORDER BY seq", id); err != nil {
		return nil, err
	}
	if run.Gates, err = listGates(ctx, db, "run_id = ? ORDER BY requested_at", id); err != nil {
		return nil, err
	}
	return run, nil
}

// ListGates returns the gates with status, or every gate when status is empty.
func (s *Service) ListGates(ctx context.Context, status string) ([]Gate, error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, err
	}
	return listGates(ctx, s.store.ReadDB(), "(? = '' OR status = ?) ORDER BY requested_at", status, status)
}

// PutPolicy stores doc as the new active policy and returns its version.
func (s *Service) PutPolicy(ctx context.Context, doc json.RawMessage) (int64, error) {
	var p Policy
	if err := json.Unmarshal(doc, &p); err != nil {
		return 0, fmt.Errorf("%w: policy: %w", ErrBadRequest, err)
	}
	var version int64
	err := s.withTx(ctx, func(t *jtx) error {
		if err := t.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) + 1 FROM engine_policy").Scan(&version); err != nil {
			return err
		}
		_, err := t.ExecContext(ctx, "INSERT INTO engine_policy (version, doc, created_at) VALUES (?, ?, ?)", version, string(doc), t.now)
		return err
	})
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	s.policy = &p
	s.mu.Unlock()
	return version, nil
}

// rule returns the active policy's rule for a call. The policy loads once.
func (s *Service) rule(ctx context.Context, server, tool string) (Rule, error) {
	s.mu.Lock()
	p := s.policy
	s.mu.Unlock()
	if p == nil {
		if err := s.ensureSchema(ctx); err != nil {
			return Rule{}, err
		}
		var doc string
		err := s.store.ReadDB().QueryRowContext(ctx, "SELECT doc FROM engine_policy ORDER BY version DESC LIMIT 1").Scan(&doc)
		p = &Policy{}
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return Rule{}, fmt.Errorf("read the policy: %w", err)
		default:
			if err := json.Unmarshal([]byte(doc), p); err != nil {
				return Rule{}, fmt.Errorf("parse the policy: %w", err)
			}
		}
		s.mu.Lock()
		s.policy = p
		s.mu.Unlock()
	}
	return p.Rule(server, tool), nil
}

// Begin journals a call before it may go upstream, and says what the caller does next.
func (s *Service) Begin(ctx context.Context, runID string, req BeginRequest) (BeginResponse, error) {
	if req.ClientCallID == "" || req.ExecutorID == "" || req.Server == "" || req.Tool == "" || req.Occurrence < 1 {
		return BeginResponse{}, fmt.Errorf("%w: begin needs client_call_id, executor_id, server, tool and occurrence", ErrBadRequest)
	}
	if len(req.Args) == 0 {
		req.Args = json.RawMessage("{}")
	}
	hash, err := ArgsHash(req.Args)
	if err != nil {
		return BeginResponse{}, fmt.Errorf("%w: %w", ErrBadRequest, err)
	}
	rule, err := s.rule(ctx, req.Server, req.Tool)
	if err != nil {
		return BeginResponse{}, err
	}
	c := &call{req: req, hash: hash, stepKey: StepKey(req.Server, req.Tool, hash, req.Occurrence), rule: rule}
	var resp BeginResponse
	err = s.withTx(ctx, func(t *jtx) error {
		var err error
		resp, err = t.begin(ctx, runID, c)
		return err
	})
	if err == nil && s.crashAfterBegin {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}
	return resp, err
}

// Complete records a call's result. A result for a step that went in doubt is still
// taken: it settles the doubt.
func (s *Service) Complete(ctx context.Context, runID string, seq int64, req CompleteRequest) (*Step, error) {
	var out *Step
	err := s.withTx(ctx, func(t *jtx) error {
		run, err := t.run(ctx, runID)
		if err != nil {
			return err
		}
		st, err := getStep(ctx, t, "run_id = ? AND seq = ?", runID, seq)
		if err != nil {
			return err
		}
		if st == nil {
			return fmt.Errorf("%w: step %d", ErrNotFound, seq)
		}
		if st.ClientCallID == nil || *st.ClientCallID != req.ClientCallID {
			return fmt.Errorf("%w: step %d belongs to another attempt", ErrConflict, seq)
		}
		out = st
		if st.Status == StatusCompleted {
			return nil
		}
		if st.Status != StatusRunning && st.Status != StatusInDoubt {
			return fmt.Errorf("%w: step %d is %s", ErrConflict, seq, st.Status)
		}
		if err := t.complete(ctx, run, st, req.Result, req.IsError); err != nil {
			return err
		}
		if st.Kind != "undo" {
			return nil
		}
		orig, err := getStep(ctx, t, "run_id = ? AND seq = ?", runID, *st.CompensatesSeq)
		if err != nil {
			return err
		}
		orig.UndoState = "done"
		if req.IsError {
			orig.UndoState = "failed"
		}
		return t.saveStep(ctx, run, orig)
	})
	s.notifyWork()
	return out, err
}

// Abandon releases a step that its caller claimed but never sent upstream, such as a
// shim whose agent closed while the call was being claimed. The step fails as not run,
// and an approval it consumed is approved again, so a retried call can adopt it.
func (s *Service) Abandon(ctx context.Context, runID string, seq int64, clientCallID string) error {
	return s.withTx(ctx, func(t *jtx) error {
		run, err := t.run(ctx, runID)
		if err != nil {
			return err
		}
		st, err := getStep(ctx, t, "run_id = ? AND seq = ?", runID, seq)
		if err != nil {
			return err
		}
		if st == nil || st.Status != StatusRunning || deref(st.ClientCallID) != clientCallID {
			return fmt.Errorf("%w: step %d is not this caller's running step", ErrConflict, seq)
		}
		if st.GateID != nil {
			if _, err := t.ExecContext(ctx, `UPDATE engine_gates SET status = 'approved', consumed_run_id = NULL,
				consumed_seq = NULL WHERE id = ? AND status = 'consumed' AND consumed_run_id = ? AND consumed_seq = ?`,
				*st.GateID, runID, seq); err != nil {
				return err
			}
		}
		reason := "abandoned before it was sent upstream"
		st.Status, st.Error, st.EndedAt = StatusFailed, &reason, &t.now
		return t.saveStep(ctx, run, st)
	})
}

// Decide records the first decision on a gate. The same decision_id again returns the
// stored gate; another decision on a decided gate fails with ErrConflict and the gate.
func (s *Service) Decide(ctx context.Context, id string, req DecisionRequest) (*Gate, error) {
	switch req.Verdict {
	case VerdictApprove, VerdictReject, VerdictGoLive, VerdictUseRecorded:
	case VerdictSupplyResult:
		if len(req.Result) == 0 {
			return nil, fmt.Errorf("%w: supply_result needs a result", ErrBadRequest)
		}
	default:
		return nil, fmt.Errorf("%w: unknown verdict %q", ErrBadRequest, req.Verdict)
	}
	if req.DecisionID == "" {
		return nil, fmt.Errorf("%w: decision_id is required", ErrBadRequest)
	}
	var out *Gate
	err := s.withTx(ctx, func(t *jtx) error {
		g, err := t.gate(ctx, id)
		if err != nil {
			return err
		}
		if err := t.expire(ctx, g); err != nil {
			return err
		}
		out = g
		if g.Status != GatePending {
			if g.DecisionID != nil && *g.DecisionID == req.DecisionID {
				return nil
			}
			return fmt.Errorf("%w: gate %s is %s", ErrConflict, id, g.Status)
		}
		status := GateApproved
		if req.Verdict == VerdictReject {
			status = GateRejected
		}
		candidate := req.CandidateSeq
		if req.Verdict == VerdictUseRecorded && candidate == nil {
			var seqs []int64
			if err := json.Unmarshal(g.Candidates, &seqs); err != nil || len(seqs) == 0 {
				return fmt.Errorf("%w: gate %s has no candidate to use", ErrBadRequest, id)
			}
			candidate = &seqs[0]
		}
		var supplied *string
		if len(req.Result) > 0 {
			result := string(req.Result)
			supplied = &result
		}
		if _, err := t.ExecContext(ctx, `UPDATE engine_gates SET status = ?, decision_id = ?, verdict = ?,
			comment = ?, supplied_output = ?, candidate_seq = ?, decided_at = ? WHERE id = ?`,
			status, req.DecisionID, req.Verdict, req.Comment, supplied, candidate, t.now, id); err != nil {
			return err
		}
		out, err = t.gate(ctx, id)
		return err
	})
	if err == nil {
		s.notifyGate(id)
	}
	return out, err
}

// WaitGate waits up to wait for the gate to leave pending. decided is false when it is
// still pending.
func (s *Service) WaitGate(ctx context.Context, id string, wait time.Duration) (g *Gate, decided bool, err error) {
	if err := s.ensureSchema(ctx); err != nil {
		return nil, false, err
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		ch := s.gateChan(id)
		g, err := getGate(ctx, s.store.ReadDB(), "id = ?", id)
		if err != nil {
			return nil, false, err
		}
		if g == nil {
			return nil, false, fmt.Errorf("%w: gate %s", ErrNotFound, id)
		}
		if g.Status != GatePending || g.ExpiresAt <= time.Now().UnixMicro() {
			return g, true, nil
		}
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-timer.C:
			return g, false, nil
		case <-ch:
		}
	}
}

// Undo plans the compensation of a run's completed write steps from req.FromSeq on, in
// reverse completion order (design 5.3), and queues them unless req.DryRun. A step that
// already has a compensation keeps it: a second click queues nothing.
func (s *Service) Undo(ctx context.Context, runID string, req UndoRequest) ([]UndoItem, error) {
	var plan []UndoItem
	err := s.withTx(ctx, func(t *jtx) error {
		run, err := t.run(ctx, runID)
		if err != nil {
			return err
		}
		var open int
		if err := t.QueryRowContext(ctx, `SELECT count(*) FROM engine_steps WHERE run_id = ? AND kind = 'mcp'
			AND effect = 'write' AND seq >= ? AND status IN ('in_doubt', 'running', 'awaiting_gate')`,
			runID, req.FromSeq).Scan(&open); err != nil {
			return err
		}
		if open > 0 {
			return fmt.Errorf("%w: %d write steps are open or in doubt; decide them first", ErrConflict, open)
		}
		steps, err := listSteps(ctx, t, `run_id = ? AND kind = 'mcp' AND effect = 'write' AND status = 'completed'
			AND is_error = 0 AND seq >= ? ORDER BY completion_ord DESC`, runID, req.FromSeq)
		if err != nil {
			return err
		}
		for i := range steps {
			item, err := t.planUndo(ctx, run, &steps[i], req.DryRun)
			if err != nil {
				return err
			}
			plan = append(plan, item)
		}
		return nil
	})
	s.notifyWork()
	return plan, err
}

// Poll hands an executor the next compensation for one of its servers, waiting up to
// wait for one. A run's compensations go out one at a time, in plan order.
func (s *Service) Poll(ctx context.Context, req PollRequest) (*Work, error) {
	if req.ExecutorID == "" || len(req.Servers) == 0 {
		return nil, fmt.Errorf("%w: poll needs executor_id and servers", ErrBadRequest)
	}
	timer := time.NewTimer(time.Duration(req.WaitMS) * time.Millisecond)
	defer timer.Stop()
	for {
		ch := s.workChan()
		var w *Work
		err := s.withTx(ctx, func(t *jtx) error {
			var err error
			w, err = t.claimUndo(ctx, req)
			return err
		})
		if err != nil || w != nil {
			return w, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return nil, nil
		case <-ch:
		}
	}
}

// attachStart counts an attachment of executorID. When its last attachment ends
// (attachEnd), its running steps go in doubt and its running compensations back to
// pending.
func (s *Service) attachStart(executorID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attached[executorID]++
}

func (s *Service) attachEnd(executorID string) {
	s.mu.Lock()
	s.attached[executorID]--
	gone := s.attached[executorID] == 0
	if gone {
		delete(s.attached, executorID)
	}
	s.mu.Unlock()
	if gone {
		s.executorLost(executorID)
	}
}

func (s *Service) isAttached(executorID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.attached[executorID] > 0
}

// SweepAfterStart waits executorGrace and then treats every executor with a running
// step that has not attached again as lost.
func (s *Service) SweepAfterStart(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(executorGrace):
	}
	var exists int
	if err := s.store.ReadDB().QueryRowContext(ctx,
		"SELECT count(*) FROM sqlite_schema WHERE name = 'engine_steps'").Scan(&exists); err != nil || exists == 0 {
		return
	}
	rows, err := s.store.ReadDB().QueryContext(ctx,
		"SELECT DISTINCT executor_id FROM engine_steps WHERE status = 'running' AND executor_id IS NOT NULL")
	if err != nil {
		slog.Warn("journal_sweep_failed", "err", err)
		return
	}
	var lost []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil && !s.isAttached(id) {
			lost = append(lost, id)
		}
	}
	_ = rows.Close()
	for _, id := range lost {
		s.executorLost(id)
	}
}

func (s *Service) executorLost(executorID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := s.withTx(ctx, func(t *jtx) error {
		steps, err := listSteps(ctx, t, "executor_id = ? AND status = 'running'", executorID)
		if err != nil {
			return err
		}
		for i := range steps {
			st := &steps[i]
			run, err := t.run(ctx, st.RunID)
			if err != nil {
				return err
			}
			st.Status = StatusInDoubt
			if st.Kind == "undo" {
				// At least once: the compensation runs again, with the same key.
				st.Status = StatusPending
			}
			if err := t.saveStep(ctx, run, st); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		slog.Warn("journal_executor_lost_failed", "executor", executorID, "err", err)
	}
	slog.Info("journal_executor_lost", "executor", executorID)
	s.notifyWork()
}

func (s *Service) gateChan(id string) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch, ok := s.gateWait[id]
	if !ok {
		ch = make(chan struct{})
		s.gateWait[id] = ch
	}
	return ch
}

func (s *Service) notifyGate(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch, ok := s.gateWait[id]; ok {
		close(ch)
		delete(s.gateWait, id)
	}
}

func (s *Service) workChan() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.work
}

func (s *Service) notifyWork() {
	s.mu.Lock()
	defer s.mu.Unlock()
	close(s.work)
	s.work = make(chan struct{})
}
