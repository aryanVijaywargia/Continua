package journal

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/db/gen/go/enginesqlite"
)

// ErrGateConflict reports a change of a gate that is not in the expected status: another
// decision, claim or expiry came first.
var ErrGateConflict = errors.New("journal: the gate is not in the expected status")

// GateKind is why a gate holds a call.
type GateKind string

// The gate kinds.
const (
	GateKindApproval   GateKind = "approval"
	GateKindDivergence GateKind = "divergence"
	GateKindInDoubt    GateKind = "in_doubt"
)

// GateStatus is where a gate is in its life.
type GateStatus string

// The gate statuses. An approved gate becomes consumed when a call claims it.
const (
	GateStatusPending   GateStatus = "pending"
	GateStatusApproved  GateStatus = "approved"
	GateStatusRejected  GateStatus = "rejected"
	GateStatusExpired   GateStatus = "expired"
	GateStatusCancelled GateStatus = "cancelled"
	GateStatusConsumed  GateStatus = "consumed"
)

// GateVerdict is a decision on a gate. UseRecorded, SupplyResult and GoLive are for
// divergence and in-doubt gates.
type GateVerdict string

// The gate verdicts.
const (
	GateVerdictApprove      GateVerdict = "approve"
	GateVerdictReject       GateVerdict = "reject"
	GateVerdictUseRecorded  GateVerdict = "use_recorded"
	GateVerdictSupplyResult GateVerdict = "supply_result"
	GateVerdictGoLive       GateVerdict = "go_live"
)

// GateScope is what a decision covers.
type GateScope string

// The decision scopes: this call; the same tool and arguments for the rest of the run;
// or this tool for the rest of the run.
const (
	GateScopeOnce        GateScope = "once"
	GateScopeRunToolArgs GateScope = "run_tool_args"
	GateScopeRunTool     GateScope = "run_tool"
)

// GateTimeoutAction is what an expired gate does with its call.
type GateTimeoutAction string

// The timeout actions.
const (
	GateTimeoutDeny  GateTimeoutAction = "deny"
	GateTimeoutAllow GateTimeoutAction = "allow"
)

// GateDecision is the first decision on a gate.
type GateDecision struct {
	// ID is the decider's id for the decision: the same id again is the same decision.
	ID      string
	Verdict GateVerdict
	Scope   GateScope
	// EditedInput is the arguments that an approval sends upstream in place of the call's. The
	// scope is GateScopeOnce then.
	EditedInput *PayloadRef
	// SuppliedOutput is the result that a human supplied.
	SuppliedOutput *PayloadRef
	// CandidateSeq is the recorded step that use_recorded chose.
	CandidateSeq *int64
	Comment      *string
	DecidedBy    string
	DecidedAt    time.Time
}

// Gate is a question to a human about one call.
type Gate struct {
	ID        uuid.UUID
	ProjectID uuid.UUID
	Kind      GateKind
	Status    GateStatus
	// RunID and Seq name the step that holds the gate. A retried call that adopts the
	// gate becomes its holder, and ProjectID its project.
	RunID uuid.UUID
	Seq   int64
	// OriginRunID is the run that opened the gate.
	OriginRunID uuid.UUID
	Server      *string
	Tool        *string
	ArgsHash    *string
	Input       *PayloadRef
	// Candidates are, for a divergence gate, the recorded steps of the source run that
	// the call can use.
	Candidates    []int64
	PolicyVersion *int64
	PolicyRule    *string
	OnTimeout     GateTimeoutAction
	RequestedAt   time.Time
	ExpiresAt     time.Time
	// Decision is nil until the first decision.
	Decision *GateDecision
	// ConsumedRunID and ConsumedSeq name the step that claimed an approved gate.
	ConsumedRunID *uuid.UUID
	ConsumedSeq   *int64
}

// Expired reports whether g is pending and its expires_at is not after now. Expiry is
// checked on read: the gate counts as expired from then on, also before a write records
// it (ExpireGates).
func (g *Gate) Expired(now time.Time) bool {
	return g.Status == GateStatusPending && !now.Before(g.ExpiresAt)
}

// ExpireOnRead shows g as expired when it expired at now, as every read of the journal
// does. A write that changes the gate works on the row as it is stored (Tx.Gate); one
// that only shows the gate calls this.
func (g *Gate) ExpireOnRead(now time.Time) {
	if g.Expired(now) {
		g.Status = GateStatusExpired
	}
}

// GateFilter selects a page of one project's gates, newest first. A nil filter field
// matches every gate. RunID matches the run that holds the gate. Status checks expiry
// on read: a pending gate that expired matches GateStatusExpired.
type GateFilter struct {
	ProjectID uuid.UUID
	Status    *GateStatus
	Kind      *GateKind
	RunID     *uuid.UUID
	// ByExpiry lists the gate that expires first at the top, and not the newest one.
	ByExpiry bool
	Limit    int
	Offset   int
}

// GateList is one page of gates, and the number of gates that the filter selects.
type GateList struct {
	Gates []Gate
	Total int
}

// InsertGate inserts g with a new id, and the transaction's time as RequestedAt, and opens its span
// under the span of its step, which must be inserted.
func (t *Tx) InsertGate(ctx context.Context, g *Gate) (Gate, error) {
	var c codec
	d := c.decision(g.Decision)
	params := enginesqlite.InsertGateParams{
		ID:                uuid.Must(uuid.NewV7()),
		ProjectID:         g.ProjectID,
		Kind:              string(g.Kind),
		Status:            string(g.Status),
		RunID:             g.RunID,
		Seq:               g.Seq,
		OriginRunID:       g.OriginRunID,
		Server:            g.Server,
		Tool:              g.Tool,
		ArgsHash:          g.ArgsHash,
		InputRef:          c.encode(g.Input),
		Candidates:        c.encode(g.Candidates),
		PolicyVersion:     g.PolicyVersion,
		PolicyRule:        g.PolicyRule,
		OnTimeout:         string(g.OnTimeout),
		RequestedAt:       t.now.UnixMicro(),
		ExpiresAt:         g.ExpiresAt.UnixMicro(),
		DecisionID:        d.id,
		Verdict:           d.verdict,
		Scope:             d.scope,
		EditedInputRef:    d.editedInput,
		SuppliedOutputRef: d.suppliedOutput,
		CandidateSeq:      d.candidateSeq,
		Comment:           d.comment,
		DecidedBy:         d.decidedBy,
		DecidedAt:         d.decidedAt,
		ConsumedRunID:     g.ConsumedRunID,
		ConsumedSeq:       g.ConsumedSeq,
	}
	if c.err != nil {
		return Gate{}, fmt.Errorf("encode the gate of %s: %w", stepName(g.RunID, g.Seq), c.err)
	}
	row, err := t.q.InsertGate(ctx, params)
	if err != nil {
		return Gate{}, fmt.Errorf("insert the gate of %s: %w", stepName(g.RunID, g.Seq), err)
	}
	inserted, err := gateFromRow(&row)
	if err != nil {
		return Gate{}, err
	}
	t.changedGates = true
	err = t.openGateSpan(ctx, &inserted)
	return inserted, err
}

// UpdateGate reads the gate with this id in this Tx, lets change edit it, and writes the
// fields that change after a gate opens: Status, its holder (ProjectID, RunID and Seq) with the
// terms that this one brings (PolicyVersion, PolicyRule, OnTimeout and ExpiresAt), Decision,
// ConsumedRunID and ConsumedSeq. It writes only when the stored gate is in status from,
// and fails with ErrGateConflict otherwise: of two decisions, or two claims, the first
// wins. The read and the write are in one Tx, so an update never writes back a copy of
// the gate that is older than an adoption or another decision. It also writes the gate's span
// (gate_spans.go).
func (t *Tx) UpdateGate(ctx context.Context, id uuid.UUID, from GateStatus, change func(*Gate)) (Gate, error) {
	g, err := t.Gate(ctx, id)
	if err != nil {
		return Gate{}, err
	}
	if g.Status != from {
		return Gate{}, fmt.Errorf("gate %s is %s, not %s: %w", id, g.Status, from, ErrGateConflict)
	}
	before := g
	change(&g)
	var c codec
	d := c.decision(g.Decision)
	if c.err != nil {
		return Gate{}, fmt.Errorf("encode gate %s: %w", id, c.err)
	}
	row, err := t.q.UpdateGate(ctx, enginesqlite.UpdateGateParams{
		ID:                id,
		Status:            string(g.Status),
		ProjectID:         g.ProjectID,
		RunID:             g.RunID,
		Seq:               g.Seq,
		PolicyVersion:     g.PolicyVersion,
		PolicyRule:        g.PolicyRule,
		OnTimeout:         string(g.OnTimeout),
		ExpiresAt:         g.ExpiresAt.UnixMicro(),
		DecisionID:        d.id,
		Verdict:           d.verdict,
		Scope:             d.scope,
		EditedInputRef:    d.editedInput,
		SuppliedOutputRef: d.suppliedOutput,
		CandidateSeq:      d.candidateSeq,
		Comment:           d.comment,
		DecidedBy:         d.decidedBy,
		DecidedAt:         d.decidedAt,
		ConsumedRunID:     g.ConsumedRunID,
		ConsumedSeq:       g.ConsumedSeq,
	})
	if err != nil {
		return Gate{}, fmt.Errorf("update gate %s: %w", id, err)
	}
	t.changedGates = true
	updated, err := gateFromRow(&row)
	if err != nil {
		return Gate{}, err
	}
	err = t.updateGateSpans(ctx, &before, &updated)
	return updated, err
}

// ChangedGates reports whether this Tx opened or changed a gate: a caller that waits for a
// decision, or for the next gate to expire, reads again after such a Tx commits.
func (t *Tx) ChangedGates() bool {
	return t.changedGates
}

// Gate returns the gate with this id, in any project, as it is stored: a pending gate
// that expired is still pending (Gate.Expired).
func (r reader) Gate(ctx context.Context, id uuid.UUID) (Gate, error) {
	row, err := r.q.GetGate(ctx, id)
	if err != nil {
		return Gate{}, rowErr(err, "gate "+id.String())
	}
	return gateFromRow(&row)
}

// GateKeyings returns the keyings of the runs that can have gates for AdoptableGates.
func (t *Tx) GateKeyings(ctx context.Context, c *PassCall, kind GateKind) ([]Keying, error) {
	rows, err := t.q.ListKeyingsOfGates(ctx, enginesqlite.ListKeyingsOfGatesParams{
		Server: c.Server, Tool: c.Tool, GateKind: string(kind), Now: t.now.UnixMicro(),
	})
	if err != nil {
		return nil, fmt.Errorf("list the keyings of the gates like those of run %s: %w", c.RunID, err)
	}
	var keyings []Keying
	for _, row := range rows {
		// Two different rows can be one keying: a run without an MCP call has none yet.
		keying := (&Run{PolicyVersion: row.PolicyVersion, MCPIgnoreArgs: boolPtr(row.McpIgnoreArgs)}).Keying()
		if !slices.Contains(keyings, keying) {
			keyings = append(keyings, keying)
		}
	}
	return keyings, nil
}

// AdoptableGates returns the gates of this kind that an equal call of c can take over, the
// decided ones first and then the oldest: nobody claimed the decision yet, and their time has not
// passed. Whether their holders are gone is not known here. With inRun they are gates of the run
// of c, else of any run in the workspace.
func (t *Tx) AdoptableGates(ctx context.Context, c *PassCall, kind GateKind, inRun bool) ([]Gate, error) {
	var run *uuid.UUID
	if inRun {
		run = &c.RunID
	}
	rows, err := t.q.ListAdoptableGates(ctx, enginesqlite.ListAdoptableGatesParams{
		Server: c.Server, Tool: c.Tool, ArgsHash: &c.ArgsHash, GateKind: string(kind), Now: t.now.UnixMicro(),
		InRun: uuidText(run), Kind: string(c.Kind), StepName: c.StepName,
	})
	if err != nil {
		return nil, fmt.Errorf("list the gates of the equal calls of run %s: %w", c.RunID, err)
	}
	return gatesFromRows(rows, t.now)
}

// RunApprovals returns the approvals in the run of c that also cover later calls of the run, and
// c by its tool, or by its tool and argument hash: those that this rule of this policy version
// asked for. An equal call of another MCP server with the same name has them too.
func (t *Tx) RunApprovals(ctx context.Context, c *PassCall, policyVersion int64, policyRule *string) ([]Gate, error) {
	rows, err := t.q.ListRunApprovals(ctx, enginesqlite.ListRunApprovalsParams{
		RunID: c.RunID, Server: c.Server, Tool: c.Tool, PolicyVersion: &policyVersion, PolicyRule: policyRule,
		Kind: string(c.Kind), ArgsHash: &c.ArgsHash, StepName: c.StepName,
	})
	if err != nil {
		return nil, fmt.Errorf("list the approvals of run %s: %w", c.RunID, err)
	}
	return gatesFromRows(rows, t.now)
}

// NarrowGateScopes makes the decisions on the gates of the step GateScopeOnce.
func (t *Tx) NarrowGateScopes(ctx context.Context, st *Step) error {
	if err := t.q.NarrowGateScopes(ctx, enginesqlite.NarrowGateScopesParams{RunID: st.RunID, Seq: st.Seq}); err != nil {
		return fmt.Errorf("narrow the decisions on %s: %w", stepName(st.RunID, st.Seq), err)
	}
	return nil
}

// GetGate returns the project's gate with this id, expired when its time passed.
func (s *Store) GetGate(ctx context.Context, projectID, id uuid.UUID) (Gate, error) {
	now := time.Now()
	return read(ctx, s, fmt.Errorf("gate %s: %w", id, ErrNotFound), func(r reader) (Gate, error) {
		row, err := r.q.GetProjectGate(ctx, enginesqlite.GetProjectGateParams{ID: id, ProjectID: projectID})
		if err != nil {
			return Gate{}, rowErr(err, "gate "+id.String())
		}
		g, err := gateFromRow(&row)
		if err != nil {
			return Gate{}, err
		}
		g.ExpireOnRead(now)
		return g, nil
	})
}

// ListGates returns the page of gates that f selects, and their number. A gate whose
// time passed is expired.
func (s *Store) ListGates(ctx context.Context, f GateFilter) (GateList, error) {
	now := time.Now()
	return read(ctx, s, nil, func(r reader) (GateList, error) {
		rows, err := r.q.ListGates(ctx, enginesqlite.ListGatesParams{
			ProjectID: f.ProjectID, Now: now.UnixMicro(), Status: optionalText(f.Status), Kind: optionalText(f.Kind),
			RunID: uuidText(f.RunID), ByExpiry: f.ByExpiry, PageLimit: int64(f.Limit), PageOffset: int64(f.Offset),
		})
		if err != nil {
			return GateList{}, fmt.Errorf("list gates: %w", err)
		}
		gates, err := gatesFromRows(rows, now)
		if err != nil {
			return GateList{}, err
		}
		total, err := r.countGates(ctx, f, now)
		if err != nil {
			return GateList{}, err
		}
		return GateList{Gates: gates, Total: total}, nil
	})
}

// CountGates returns the number of gates that f selects. It ignores Limit and Offset.
func (s *Store) CountGates(ctx context.Context, f GateFilter) (int, error) {
	now := time.Now()
	return read(ctx, s, nil, func(r reader) (int, error) { return r.countGates(ctx, f, now) })
}

func (r reader) countGates(ctx context.Context, f GateFilter, now time.Time) (int, error) {
	n, err := r.q.CountGates(ctx, enginesqlite.CountGatesParams{
		ProjectID: f.ProjectID, Now: now.UnixMicro(), Status: optionalText(f.Status), Kind: optionalText(f.Kind),
		RunID: uuidText(f.RunID),
	})
	if err != nil {
		return 0, fmt.Errorf("count gates: %w", err)
	}
	return int(n), nil
}

// CancelGates cancels the run's pending gates, except those of an undo, which goes on after the
// end of the run. A gate that expired stays expired.
func (t *Tx) CancelGates(ctx context.Context, runID uuid.UUID) error {
	ids, err := t.q.ListOpenRunGates(ctx, enginesqlite.ListOpenRunGatesParams{RunID: runID, Now: t.now.UnixMicro()})
	if err != nil {
		return fmt.Errorf("list the open gates of run %s: %w", runID, err)
	}
	return t.endGates(ctx, ids, GateStatusCancelled)
}

// CancelProgramGates cancels the pending gates of the calls of an SDK program in the run, and returns
// the seqs of their steps. Once the run ended, nobody can use a decision on them. The gates of MCP
// calls stay: an equal call of a later run can take them over.
func (t *Tx) CancelProgramGates(ctx context.Context, runID uuid.UUID) (seqs []int64, err error) {
	rows, err := t.q.ListOpenProgramGates(ctx, enginesqlite.ListOpenProgramGatesParams{RunID: runID, Now: t.now.UnixMicro()})
	if err != nil {
		return nil, fmt.Errorf("list the open gates of the program in run %s: %w", runID, err)
	}
	ids := make([]uuid.UUID, 0, len(rows))
	for i := range rows {
		ids, seqs = append(ids, rows[i].ID), append(seqs, rows[i].Seq)
	}
	return seqs, t.endGates(ctx, ids, GateStatusCancelled)
}

// runGates returns the gates that the run holds or opened, oldest first. A gate whose
// time passed at now is expired.
func (r reader) runGates(ctx context.Context, runID uuid.UUID, now time.Time) ([]Gate, error) {
	rows, err := r.q.ListRunGates(ctx, runID)
	if err != nil {
		return nil, fmt.Errorf("list the gates of run %s: %w", runID, err)
	}
	return gatesFromRows(rows, now)
}

// gatesFromRows returns the gates of a read at now.
func gatesFromRows(rows []enginesqlite.EngineGate, now time.Time) ([]Gate, error) {
	gates := make([]Gate, 0, len(rows))
	for i := range rows {
		g, err := gateFromRow(&rows[i])
		if err != nil {
			return nil, err
		}
		g.ExpireOnRead(now)
		gates = append(gates, g)
	}
	return gates, nil
}

func gateFromRow(row *enginesqlite.EngineGate) (Gate, error) {
	g := Gate{
		ID:            row.ID,
		ProjectID:     row.ProjectID,
		Kind:          GateKind(row.Kind),
		Status:        GateStatus(row.Status),
		RunID:         row.RunID,
		Seq:           row.Seq,
		OriginRunID:   row.OriginRunID,
		Server:        row.Server,
		Tool:          row.Tool,
		ArgsHash:      row.ArgsHash,
		PolicyVersion: row.PolicyVersion,
		PolicyRule:    row.PolicyRule,
		OnTimeout:     GateTimeoutAction(row.OnTimeout),
		RequestedAt:   fromMicros(row.RequestedAt),
		ExpiresAt:     fromMicros(row.ExpiresAt),
		ConsumedRunID: row.ConsumedRunID,
		ConsumedSeq:   row.ConsumedSeq,
	}
	var c codec
	c.decode(row.InputRef, &g.Input)
	c.decode(row.Candidates, &g.Candidates)
	// The schema sets the decision's required columns together or not at all.
	if row.DecisionID != nil {
		g.Decision = &GateDecision{
			ID:           *row.DecisionID,
			Verdict:      GateVerdict(*row.Verdict),
			Scope:        GateScope(*row.Scope),
			CandidateSeq: row.CandidateSeq,
			Comment:      row.Comment,
			DecidedBy:    *row.DecidedBy,
			DecidedAt:    fromMicros(*row.DecidedAt),
		}
		c.decode(row.EditedInputRef, &g.Decision.EditedInput)
		c.decode(row.SuppliedOutputRef, &g.Decision.SuppliedOutput)
	}
	if c.err != nil {
		return Gate{}, fmt.Errorf("decode gate %s: %w", row.ID, c.err)
	}
	return g, nil
}

// decisionColumns is a gate's decision as its columns, all NULL for none.
type decisionColumns struct {
	id, verdict, scope, editedInput, suppliedOutput, comment, decidedBy *string
	candidateSeq, decidedAt                                             *int64
}

func (c *codec) decision(d *GateDecision) decisionColumns {
	if d == nil {
		return decisionColumns{}
	}
	return decisionColumns{
		id:             &d.ID,
		verdict:        optionalText(&d.Verdict),
		scope:          optionalText(&d.Scope),
		editedInput:    c.encode(d.EditedInput),
		suppliedOutput: c.encode(d.SuppliedOutput),
		comment:        d.Comment,
		decidedBy:      &d.DecidedBy,
		candidateSeq:   d.CandidateSeq,
		decidedAt:      microsPtr(&d.DecidedAt),
	}
}

// uuidText binds an optional id filter as nullable text.
func uuidText(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	text := id.String()
	return &text
}
