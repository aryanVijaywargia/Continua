package journal

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/store"
)

// call is one calls:begin request, keyed.
type call struct {
	req     BeginRequest
	hash    string
	stepKey string
	rule    Rule
}

// begin decides a call, in this order: the same attempt again (client_call_id), the
// same step again in a resumed run (step_key), the replay set, then policy.
func (t *jtx) begin(ctx context.Context, runID string, c *call) (BeginResponse, error) {
	run, err := t.run(ctx, runID)
	if err != nil {
		return BeginResponse{}, err
	}
	st, err := getStep(ctx, t, "run_id = ? AND client_call_id = ?", runID, c.req.ClientCallID)
	if err != nil {
		return BeginResponse{}, err
	}
	if st != nil {
		return t.reattach(ctx, run, st)
	}
	if st, err = getStep(ctx, t, "run_id = ? AND step_key = ?", runID, c.stepKey); err != nil {
		return BeginResponse{}, err
	}
	if st != nil {
		return t.resume(ctx, run, st, c)
	}
	if run.Mode == "replay" && !run.ReplayReleased {
		resp, handled, err := t.matchReplay(ctx, run, c)
		if err != nil || handled {
			return resp, err
		}
	}
	return t.live(ctx, run, c)
}

// reattach answers the caller that began this step. It asks again only before it sent
// the call upstream, so a running or in-doubt step may run.
func (t *jtx) reattach(ctx context.Context, run *Run, st *Step) (BeginResponse, error) {
	switch st.Status {
	case StatusRunning, StatusInDoubt:
		st.Status = StatusRunning
		if err := t.saveStep(ctx, run, st); err != nil {
			return BeginResponse{}, err
		}
		return execute(st), nil
	case StatusCompleted, StatusReplayed:
		return replay(st), nil
	case StatusAwaitingGate:
		return t.followGate(ctx, run, st)
	default:
		return deny(st, deref(st.Error)), nil
	}
}

// resume answers a new caller for a step the run already has: the agent repeated its
// task after a crash. A recorded result returns; a write that may have run opens an
// in-doubt gate; a read runs again.
func (t *jtx) resume(ctx context.Context, run *Run, st *Step, c *call) (BeginResponse, error) {
	switch st.Status {
	case StatusCompleted, StatusReplayed:
		return replay(st), nil
	case StatusFailed, StatusSuperseded:
		return deny(st, deref(st.Error)), nil
	case StatusRunning:
		if st.ExecutorID != nil && t.s.isAttached(*st.ExecutorID) {
			return deny(st, "this call is running in another executor"), nil
		}
	}
	st.ClientCallID, st.ExecutorID = &c.req.ClientCallID, &c.req.ExecutorID
	if st.Status == StatusAwaitingGate {
		if err := t.saveStep(ctx, run, st); err != nil {
			return BeginResponse{}, err
		}
		return t.followGate(ctx, run, st)
	}
	// running with a lost executor, or in_doubt.
	if st.Effect == EffectRead {
		st.Status, st.Attempt = StatusRunning, st.Attempt+1
		if err := t.saveStep(ctx, run, st); err != nil {
			return BeginResponse{}, err
		}
		return execute(st), nil
	}
	g, err := t.newGate(ctx, st, GateInDoubt, c.rule, nil)
	if err != nil {
		return BeginResponse{}, err
	}
	st.Status, st.GateID = StatusAwaitingGate, &g.ID
	if err := t.saveStep(ctx, run, st); err != nil {
		return BeginResponse{}, err
	}
	return wait(st, g), nil
}

// matchReplay serves a call from the replay set (design 3.3). handled is false when the
// call goes on to live policy: a read miss, or a set that is used up.
func (t *jtx) matchReplay(ctx context.Context, run *Run, c *call) (BeginResponse, bool, error) {
	const unconsumed = `run_id = ? AND kind = 'mcp' AND status IN ('completed', 'replayed')
		AND (? IS NULL OR seq <= ?)
		AND seq NOT IN (SELECT source_seq FROM engine_steps WHERE run_id = ? AND source_seq IS NOT NULL)`
	set := []any{*run.SourceRunID, run.ReplayThroughSeq, run.ReplayThroughSeq, run.ID}
	hit, err := getStep(ctx, t, unconsumed+" AND step_key = ? ORDER BY seq LIMIT 1", append(set, c.stepKey)...)
	if err != nil {
		return BeginResponse{}, false, err
	}
	if hit != nil {
		st, err := t.newStep(ctx, run, c, StatusReplayed)
		if err != nil {
			return BeginResponse{}, false, err
		}
		st.SourceSeq, st.Output, st.IsError, st.EndedAt = &hit.Seq, hit.Output, hit.IsError, &t.now
		if err := t.insertStep(ctx, run, st); err != nil {
			return BeginResponse{}, false, err
		}
		return replay(st), true, nil
	}
	left, err := listSteps(ctx, t, unconsumed+" ORDER BY seq", set...)
	if err != nil {
		return BeginResponse{}, false, err
	}
	if len(left) == 0 || c.rule.Effect == EffectRead {
		return BeginResponse{}, false, nil
	}
	candidates := []int64{}
	for _, s := range left {
		if s.Server == c.req.Server && s.Tool == c.req.Tool {
			candidates = append(candidates, s.Seq)
		}
	}
	st, err := t.newStep(ctx, run, c, StatusAwaitingGate)
	if err != nil {
		return BeginResponse{}, false, err
	}
	g, err := t.newGate(ctx, st, GateDivergence, c.rule, candidates)
	if err != nil {
		return BeginResponse{}, false, err
	}
	st.GateID = &g.ID
	if err := t.insertStep(ctx, run, st); err != nil {
		return BeginResponse{}, false, err
	}
	return wait(st, g), true, nil
}

// live applies policy. A call that needs approval adopts an open or decided approval
// for the same server, tool and arguments whose holder is gone (design 4.3).
func (t *jtx) live(ctx context.Context, run *Run, c *call) (BeginResponse, error) {
	switch c.rule.Verdict {
	case VerdictDeny:
		st, err := t.newStep(ctx, run, c, StatusFailed)
		if err != nil {
			return BeginResponse{}, err
		}
		reason := "policy_denied"
		st.Error, st.EndedAt = &reason, &t.now
		return deny(st, "denied by policy"), t.insertStep(ctx, run, st)
	case VerdictApproval:
		return t.approval(ctx, run, c)
	}
	st, err := t.newStep(ctx, run, c, StatusRunning)
	if err != nil {
		return BeginResponse{}, err
	}
	return execute(st), t.insertStep(ctx, run, st)
}

func (t *jtx) approval(ctx context.Context, run *Run, c *call) (BeginResponse, error) {
	g, err := t.adoptable(ctx, c)
	if err != nil {
		return BeginResponse{}, err
	}
	if g == nil {
		st, err := t.newStep(ctx, run, c, StatusAwaitingGate)
		if err != nil {
			return BeginResponse{}, err
		}
		g, err := t.newGate(ctx, st, GateApproval, c.rule, nil)
		if err != nil {
			return BeginResponse{}, err
		}
		st.GateID = &g.ID
		return wait(st, g), t.insertStep(ctx, run, st)
	}
	// Adopt: the old holder's step is superseded, and the gate now points at the new one.
	st, err := t.newStep(ctx, run, c, StatusAwaitingGate)
	if err != nil {
		return BeginResponse{}, err
	}
	st.GateID = &g.ID
	if err := t.insertStep(ctx, run, st); err != nil {
		return BeginResponse{}, err
	}
	if err := t.supersede(ctx, g.RunID, g.Seq, fmt.Sprintf("adopted by run %s step %d", run.ID, st.Seq)); err != nil {
		return BeginResponse{}, err
	}
	if _, err := t.ExecContext(ctx, "UPDATE engine_gates SET run_id = ?, seq = ? WHERE id = ?", run.ID, st.Seq, g.ID); err != nil {
		return BeginResponse{}, err
	}
	return t.followGate(ctx, run, st)
}

// adoptable returns an unexpired approval gate for the call's server, tool and argument
// hash whose holder is not attached.
func (t *jtx) adoptable(ctx context.Context, c *call) (*Gate, error) {
	gates, err := listGates(ctx, t, `kind = 'approval' AND server = ? AND tool = ? AND args_hash = ?
		AND status IN ('pending', 'approved', 'rejected') AND expires_at > ? ORDER BY requested_at`,
		c.req.Server, c.req.Tool, c.hash, t.now)
	if err != nil {
		return nil, err
	}
	for i := range gates {
		holder, err := getStep(ctx, t, "run_id = ? AND seq = ?", gates[i].RunID, gates[i].Seq)
		if err != nil {
			return nil, err
		}
		if holder == nil || holder.Status != StatusAwaitingGate || holder.ExecutorID == nil || !t.s.isAttached(*holder.ExecutorID) {
			return &gates[i], nil
		}
	}
	return nil, nil
}

func (t *jtx) supersede(ctx context.Context, runID string, seq int64, reason string) error {
	st, err := getStep(ctx, t, "run_id = ? AND seq = ?", runID, seq)
	if err != nil || st == nil || st.Status != StatusAwaitingGate {
		return err
	}
	run, err := t.run(ctx, runID)
	if err != nil {
		return err
	}
	st.Status, st.Error, st.EndedAt = StatusSuperseded, &reason, &t.now
	return t.saveStep(ctx, run, st)
}

// followGate answers a step that waits on a gate: wait, run, return a result, or deny.
// Claiming a decided gate consumes it, so an approval runs one call.
func (t *jtx) followGate(ctx context.Context, run *Run, st *Step) (BeginResponse, error) {
	g, err := t.gate(ctx, *st.GateID)
	if err != nil {
		return BeginResponse{}, err
	}
	if err := t.expire(ctx, g); err != nil {
		return BeginResponse{}, err
	}
	switch g.Status {
	case GatePending:
		return wait(st, g), nil
	case GateConsumed:
		if deref(g.ConsumedRunID) == st.RunID && g.ConsumedSeq != nil && *g.ConsumedSeq == st.Seq && st.Status == StatusRunning {
			return execute(st), nil
		}
		return t.fail(ctx, run, st, fmt.Sprintf("the approval was used by run %s step %d", deref(g.ConsumedRunID), deref(g.ConsumedSeq)))
	case GateRejected, GateExpired:
		reason := "rejected in Continua"
		if g.Status == GateExpired {
			reason = "the approval expired"
		}
		if c := deref(g.Comment); c != "" {
			reason += ": " + c
		}
		return t.fail(ctx, run, st, reason)
	}
	if _, err := t.ExecContext(ctx, "UPDATE engine_gates SET status = 'consumed', consumed_run_id = ?, consumed_seq = ? WHERE id = ?",
		st.RunID, st.Seq, g.ID); err != nil {
		return BeginResponse{}, err
	}
	switch deref(g.Verdict) {
	case VerdictUseRecorded:
		src, err := getStep(ctx, t, "run_id = ? AND seq = ?", deref(run.SourceRunID), deref(g.CandidateSeq))
		if err != nil {
			return BeginResponse{}, err
		}
		if src == nil {
			return t.fail(ctx, run, st, "the chosen recorded step does not exist")
		}
		st.Status, st.SourceSeq, st.Output, st.IsError, st.EndedAt = StatusReplayed, &src.Seq, src.Output, src.IsError, &t.now
		return replay(st), t.saveStep(ctx, run, st)
	case VerdictSupplyResult:
		st.Status, st.Output, st.EndedAt = StatusCompleted, g.SuppliedOutput, &t.now
		return replay(st), t.saveStep(ctx, run, st)
	case VerdictGoLive:
		if _, err := t.ExecContext(ctx, "UPDATE engine_runs SET replay_released = 1 WHERE id = ?", run.ID); err != nil {
			return BeginResponse{}, err
		}
	}
	st.Status, st.Attempt = StatusRunning, st.Attempt+1
	return execute(st), t.saveStep(ctx, run, st)
}

func (t *jtx) fail(ctx context.Context, run *Run, st *Step, reason string) (BeginResponse, error) {
	st.Status, st.Error, st.EndedAt = StatusFailed, &reason, &t.now
	return deny(st, reason), t.saveStep(ctx, run, st)
}

// complete records a result, its completion order and the resolved compensator.
func (t *jtx) complete(ctx context.Context, run *Run, st *Step, result json.RawMessage, isError bool) error {
	var ord int64
	if err := t.QueryRowContext(ctx, "SELECT COALESCE(MAX(completion_ord), 0) + 1 FROM engine_steps WHERE run_id = ?",
		run.ID).Scan(&ord); err != nil {
		return err
	}
	st.Status, st.Output, st.IsError, st.EndedAt, st.CompletionOrd = StatusCompleted, result, isError, &t.now, &ord
	if st.Kind == "mcp" && st.Effect == EffectWrite && !isError {
		rule, err := t.s.rule(ctx, st.Server, st.Tool)
		if err != nil {
			return err
		}
		if rule.Undo != nil {
			if spec, ok := resolveUndo(rule.Undo, st.Input, result); ok {
				if st.UndoSpec, err = json.Marshal(spec); err != nil {
					return err
				}
				st.UndoState = "available"
			}
		}
	}
	return t.saveStep(ctx, run, st)
}

// planUndo returns the plan line of one completed write step, and queues its
// compensation unless dryRun or one exists already.
func (t *jtx) planUndo(ctx context.Context, run *Run, st *Step, dryRun bool) (UndoItem, error) {
	item := UndoItem{Seq: st.Seq, Tool: st.Tool, CompletionOrd: deref(st.CompletionOrd)}
	if len(st.UndoSpec) == 0 {
		item.State = "cannot_undo"
		return item, nil
	}
	comp, err := getStep(ctx, t, "run_id = ? AND compensates_seq = ?", run.ID, st.Seq)
	if err != nil {
		return item, err
	}
	if comp != nil {
		item.State, item.CompensationSeq = comp.Status, &comp.Seq
		return item, nil
	}
	if dryRun {
		item.State = "planned"
		return item, nil
	}
	var spec undoCall
	if err := json.Unmarshal(st.UndoSpec, &spec); err != nil {
		return item, err
	}
	args, err := json.Marshal(spec.Args)
	if err != nil {
		return item, err
	}
	hash, err := ArgsHash(args)
	if err != nil {
		return item, err
	}
	seq, err := t.nextSeq(ctx, run.ID)
	if err != nil {
		return item, err
	}
	pos := -deref(st.CompletionOrd)
	u := &Step{
		RunID: run.ID, Seq: seq, StepKey: fmt.Sprintf("undo:%s:%d", run.ID, st.Seq), Kind: "undo",
		Server: st.Server, Tool: spec.Tool, ArgsHash: hash, Effect: EffectWrite, Status: StatusPending,
		Input: args, CompensatesSeq: &st.Seq, PlanPos: &pos, UndoState: "none",
		SpanID: fmt.Sprintf("step-%d", seq), StartedAt: t.now,
	}
	if err := t.insertStep(ctx, run, u); err != nil {
		return item, err
	}
	st.UndoState = "queued"
	item.State, item.CompensationSeq = StatusPending, &seq
	return item, t.saveStep(ctx, run, st)
}

// claimUndo takes the next pending compensation whose earlier ones in the plan all
// completed without error.
func (t *jtx) claimUndo(ctx context.Context, req PollRequest) (*Work, error) {
	in := strings.TrimSuffix(strings.Repeat("?,", len(req.Servers)), ",")
	args := make([]any, len(req.Servers))
	for i, s := range req.Servers {
		args[i] = s
	}
	st, err := getStep(ctx, t, `kind = 'undo' AND status = 'pending' AND server IN (`+in+`)
		AND NOT EXISTS (SELECT 1 FROM engine_steps p WHERE p.run_id = engine_steps.run_id AND p.kind = 'undo'
			AND p.plan_pos < engine_steps.plan_pos AND (p.status != 'completed' OR p.is_error = 1))
		ORDER BY run_id, plan_pos LIMIT 1`, args...)
	if err != nil || st == nil {
		return nil, err
	}
	run, err := t.run(ctx, st.RunID)
	if err != nil {
		return nil, err
	}
	clientCallID := fmt.Sprintf("undo:%d:%s:%d", st.Seq, req.ExecutorID, st.Attempt+1)
	st.Status, st.Attempt, st.ExecutorID, st.ClientCallID = StatusRunning, st.Attempt+1, &req.ExecutorID, &clientCallID
	if err := t.saveStep(ctx, run, st); err != nil {
		return nil, err
	}
	return &Work{
		RunID: st.RunID, Seq: st.Seq, ClientCallID: clientCallID, Server: st.Server, Tool: st.Tool,
		Args: st.Input, IdempotencyKey: fmt.Sprintf("undo:%s:%d", st.RunID, *st.CompensatesSeq), Attempt: st.Attempt,
	}, nil
}

func (t *jtx) newStep(ctx context.Context, run *Run, c *call, status string) (*Step, error) {
	seq, err := t.nextSeq(ctx, run.ID)
	if err != nil {
		return nil, err
	}
	st := &Step{
		RunID: run.ID, Seq: seq, StepKey: c.stepKey, Kind: "mcp", Server: c.req.Server, Tool: c.req.Tool,
		ArgsHash: c.hash, Effect: c.rule.Effect, Status: status, Input: c.req.Args,
		ClientCallID: &c.req.ClientCallID, ExecutorID: &c.req.ExecutorID, UndoState: "none",
		SpanID: fmt.Sprintf("step-%d", seq), StartedAt: t.now,
	}
	if status == StatusRunning {
		st.Attempt = 1
	}
	return st, nil
}

func (t *jtx) nextSeq(ctx context.Context, runID string) (int64, error) {
	var seq int64
	err := t.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) + 1 FROM engine_steps WHERE run_id = ?", runID).Scan(&seq)
	return seq, err
}

func (t *jtx) newGate(ctx context.Context, st *Step, kind string, rule Rule, candidates []int64) (*Gate, error) {
	g := &Gate{
		ID: "g_" + uuid.Must(uuid.NewV7()).String(), Kind: kind, RunID: st.RunID, Seq: st.Seq,
		Server: st.Server, Tool: st.Tool, ArgsHash: st.ArgsHash, Status: GatePending,
		RequestedAt: t.now, ExpiresAt: t.now + rule.GateTimeout.Microseconds(),
	}
	var cands *string
	if candidates != nil {
		b, err := json.Marshal(candidates)
		if err != nil {
			return nil, err
		}
		g.Candidates, cands = b, new(string)
		*cands = string(b)
	}
	_, err := t.ExecContext(ctx, `INSERT INTO engine_gates (id, kind, run_id, seq, server, tool, args_hash,
		candidates, status, requested_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.ID, g.Kind, g.RunID, g.Seq, g.Server, g.Tool, g.ArgsHash, cands, g.Status, g.RequestedAt, g.ExpiresAt)
	if err != nil {
		return nil, fmt.Errorf("insert gate: %w", err)
	}
	return g, nil
}

// expire writes expired on a pending gate whose time has passed (design 4.2).
func (t *jtx) expire(ctx context.Context, g *Gate) error {
	if g.Status != GatePending || g.ExpiresAt > t.now {
		return nil
	}
	g.Status = GateExpired
	_, err := t.ExecContext(ctx, "UPDATE engine_gates SET status = 'expired' WHERE id = ?", g.ID)
	return err
}

func (t *jtx) run(ctx context.Context, id string) (*Run, error) {
	return scanRun(t.QueryRowContext(ctx, "SELECT "+runCols+" FROM engine_runs WHERE id = ?", id))
}

func (t *jtx) gate(ctx context.Context, id string) (*Gate, error) {
	g, err := getGate(ctx, t, "id = ?", id)
	if err == nil && g == nil {
		err = fmt.Errorf("%w: gate %s", ErrNotFound, id)
	}
	return g, err
}

func (t *jtx) insertStep(ctx context.Context, run *Run, st *Step) error {
	_, err := t.ExecContext(ctx, `INSERT INTO engine_steps (run_id, seq, step_key, kind, server, tool, args_hash,
		effect, status, input, span_id, started_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		st.RunID, st.Seq, st.StepKey, st.Kind, st.Server, st.Tool, st.ArgsHash, st.Effect, st.Status,
		string(st.Input), st.SpanID, st.StartedAt)
	if err != nil {
		return fmt.Errorf("insert step %s: %w", st.StepKey, err)
	}
	return t.saveStep(ctx, run, st)
}

// saveStep writes the step's mutable columns and its span, in the same transaction.
func (t *jtx) saveStep(ctx context.Context, run *Run, st *Step) error {
	_, err := t.ExecContext(ctx, `UPDATE engine_steps SET status = ?, output = ?, is_error = ?, error = ?,
		client_call_id = ?, executor_id = ?, attempt = ?, gate_id = ?, source_seq = ?, completion_ord = ?,
		compensates_seq = ?, plan_pos = ?, undo_state = ?, undo_spec = ?, ended_at = ?
		WHERE run_id = ? AND seq = ?`,
		st.Status, rawText(st.Output), st.IsError, st.Error, st.ClientCallID, st.ExecutorID, st.Attempt, st.GateID,
		st.SourceSeq, st.CompletionOrd, st.CompensatesSeq, st.PlanPos, st.UndoState, rawText(st.UndoSpec),
		st.EndedAt, st.RunID, st.Seq)
	if err != nil {
		return fmt.Errorf("update step %d: %w", st.Seq, err)
	}
	return t.writeSpan(ctx, run, st)
}

// spanPayloadLimit is the span payload size above which the span keeps a marker only;
// the step keeps the whole value.
const spanPayloadLimit = 64 << 10

func (t *jtx) writeSpan(ctx context.Context, run *Run, st *Step) error {
	traceID, err := uuid.Parse(run.TraceID)
	if err != nil {
		return err
	}
	status := "running"
	switch st.Status {
	case StatusCompleted, StatusReplayed:
		status = "completed"
		if st.IsError {
			status = "failed"
		}
	case StatusFailed, StatusSuperseded:
		status = "failed"
	}
	meta, err := json.Marshal(map[string]any{"engine": map[string]any{
		"run_id": run.ID, "seq": st.Seq, "step_key": st.StepKey, "kind": st.Kind, "status": st.Status,
		"effect": st.Effect, "replayed": st.Status == StatusReplayed, "gate_id": st.GateID, "source_seq": st.SourceSeq,
	}})
	if err != nil {
		return err
	}
	name := st.Server + "/" + st.Tool
	if st.Kind == "undo" {
		name = "undo " + name
	}
	seq := int32(st.Seq)
	params := &store.UpsertSpanParams{
		ProjectID: t.s.projectID, TraceID: traceID, SpanID: st.SpanID, Name: name, Type: "tool",
		Status: status, StatusMessage: st.Error, Level: "default", StartTime: time.UnixMicro(st.StartedAt),
		Input: clip(st.Input), Output: clip(st.Output), Metadata: meta, Sequence: &seq,
	}
	if st.EndedAt != nil {
		end := time.UnixMicro(*st.EndedAt)
		params.EndTime = &end
	}
	if err := t.st.UpsertSpan(ctx, params); err != nil {
		return fmt.Errorf("write the span of step %d: %w", st.Seq, err)
	}
	return t.st.RollupTrace(ctx, traceID)
}

func clip(v json.RawMessage) json.RawMessage {
	if len(v) > spanPayloadLimit {
		return json.RawMessage(`{"_truncated":true}`)
	}
	return v
}

func execute(st *Step) BeginResponse {
	return BeginResponse{Seq: st.Seq, StepKey: st.StepKey, Action: ActionExecute}
}

func replay(st *Step) BeginResponse {
	return BeginResponse{Seq: st.Seq, StepKey: st.StepKey, Action: ActionReplay, Result: st.Output, IsError: st.IsError}
}

func wait(st *Step, g *Gate) BeginResponse {
	return BeginResponse{Seq: st.Seq, StepKey: st.StepKey, Action: ActionWait, Gate: g}
}

func deny(st *Step, reason string) BeginResponse {
	return BeginResponse{Seq: st.Seq, StepKey: st.StepKey, Action: ActionDeny, Reason: reason}
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func rawText(v json.RawMessage) *string {
	if len(v) == 0 {
		return nil
	}
	s := string(v)
	return &s
}

// Scanning.

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type scanner interface{ Scan(dest ...any) error }

const runCols = "id, name, mode, source_run_id, replay_through_seq, replay_released, trace_id, created_at"

func scanRun(r scanner) (*Run, error) {
	var run Run
	err := r.Scan(&run.ID, &run.Name, &run.Mode, &run.SourceRunID, &run.ReplayThroughSeq, &run.ReplayReleased, &run.TraceID, &run.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: run", ErrNotFound)
	}
	return &run, err
}

const stepCols = `run_id, seq, step_key, kind, server, tool, args_hash, effect, status, input, output, is_error,
	error, client_call_id, executor_id, attempt, gate_id, source_seq, completion_ord, compensates_seq, plan_pos,
	undo_state, undo_spec, span_id, started_at, ended_at`

func scanStep(r scanner) (*Step, error) {
	var st Step
	var input string
	var output, undoSpec *string
	err := r.Scan(&st.RunID, &st.Seq, &st.StepKey, &st.Kind, &st.Server, &st.Tool, &st.ArgsHash, &st.Effect,
		&st.Status, &input, &output, &st.IsError, &st.Error, &st.ClientCallID, &st.ExecutorID, &st.Attempt,
		&st.GateID, &st.SourceSeq, &st.CompletionOrd, &st.CompensatesSeq, &st.PlanPos, &st.UndoState, &undoSpec,
		&st.SpanID, &st.StartedAt, &st.EndedAt)
	if err != nil {
		return nil, err
	}
	st.Input = json.RawMessage(input)
	if output != nil {
		st.Output = json.RawMessage(*output)
	}
	if undoSpec != nil {
		st.UndoSpec = json.RawMessage(*undoSpec)
	}
	return &st, nil
}

func getStep(ctx context.Context, q queryer, where string, args ...any) (*Step, error) {
	st, err := scanStep(q.QueryRowContext(ctx, "SELECT "+stepCols+" FROM engine_steps WHERE "+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return st, err
}

func listSteps(ctx context.Context, q queryer, where string, args ...any) ([]Step, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+stepCols+" FROM engine_steps WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var steps []Step
	for rows.Next() {
		st, err := scanStep(rows)
		if err != nil {
			return nil, err
		}
		steps = append(steps, *st)
	}
	return steps, rows.Err()
}

const gateCols = `id, kind, run_id, seq, server, tool, args_hash, candidates, status, requested_at, expires_at,
	decision_id, verdict, candidate_seq, supplied_output, comment, decided_at, consumed_run_id, consumed_seq`

func scanGate(r scanner) (*Gate, error) {
	var g Gate
	var candidates, supplied *string
	err := r.Scan(&g.ID, &g.Kind, &g.RunID, &g.Seq, &g.Server, &g.Tool, &g.ArgsHash, &candidates, &g.Status,
		&g.RequestedAt, &g.ExpiresAt, &g.DecisionID, &g.Verdict, &g.CandidateSeq, &supplied, &g.Comment,
		&g.DecidedAt, &g.ConsumedRunID, &g.ConsumedSeq)
	if err != nil {
		return nil, err
	}
	if candidates != nil {
		g.Candidates = json.RawMessage(*candidates)
	}
	if supplied != nil {
		g.SuppliedOutput = json.RawMessage(*supplied)
	}
	return &g, nil
}

func getGate(ctx context.Context, q queryer, where string, args ...any) (*Gate, error) {
	g, err := scanGate(q.QueryRowContext(ctx, "SELECT "+gateCols+" FROM engine_gates WHERE "+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return g, err
}

func listGates(ctx context.Context, q queryer, where string, args ...any) ([]Gate, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+gateCols+" FROM engine_gates WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	gates := []Gate{}
	for rows.Next() {
		g, err := scanGate(rows)
		if err != nil {
			return nil, err
		}
		gates = append(gates, *g)
	}
	return gates, rows.Err()
}
