package journal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/db/gen/go/enginesqlite"
)

// The span of a gate (#599) is the audit record of a question to a human: a child of the span of
// the step that holds the gate, open from the request to the decision. InsertGate, UpdateGate and
// CancelGates write it in the transaction of the gate, so every kind of gate has one, and a caller
// does nothing for it. As that of a step, it is the journal's: ingest does not change it.
//
// The span shows the decision, not the claim: a gate that a call consumes keeps the span as it is.
//
// A gate that another step adopts (#589) gets a span under each step that held it. The decision is
// about the call that then runs, so it must show in the trace of that call; and the trace of the
// first call must still show that it asked. So a change that moves the holder ends an open span
// of the old step as taken over, and opens one under the new step from that moment. A decision that
// came before the move shows in both. The change must set RunID and Seq in UpdateGate, once the new
// step is inserted; it needs nothing else.
//
// A pending gate whose time passed counts as expired for each read, but a span cannot: the trace
// reads know nothing of the engine. So the owner of the engine records each expiry when it is due
// (ExpireGates), and the span ends at the time that the gate expired, not when it was recorded.

const (
	spanRunning   = "running"
	spanCompleted = "completed"
	// gateTakenOver is the status, in the output of a span, of a gate that another step adopted.
	gateTakenOver = "taken_over"
)

// gateRequest is the input of the span of a gate. The arguments of the call are in the span of the
// step.
type gateRequest struct {
	Kind          GateKind          `json:"kind"`
	Server        *string           `json:"server,omitempty"`
	Tool          *string           `json:"tool,omitempty"`
	StepName      *string           `json:"step_name,omitempty"`
	Candidates    []int64           `json:"candidates,omitempty"`
	PolicyVersion *int64            `json:"policy_version,omitempty"`
	PolicyRule    *string           `json:"policy_rule,omitempty"`
	RequestedAt   time.Time         `json:"requested_at"`
	ExpiresAt     time.Time         `json:"expires_at"`
	OnTimeout     GateTimeoutAction `json:"on_timeout"`
}

// gateOutcome is the output of the span of a gate that waits no more.
type gateOutcome struct {
	// Status is approved, rejected, expired, cancelled or taken_over.
	Status       string      `json:"status"`
	Verdict      GateVerdict `json:"verdict,omitempty"`
	Actor        string      `json:"actor,omitempty"`
	Comment      *string     `json:"comment,omitempty"`
	Scope        GateScope   `json:"scope,omitempty"`
	CandidateSeq *int64      `json:"candidate_seq,omitempty"`
	// EditedArguments is true when the call goes upstream with other arguments, which the step has.
	EditedArguments bool       `json:"edited_arguments,omitempty"`
	DecidedAt       *time.Time `json:"decided_at,omitempty"`
	// TakenOverBy is the step that adopted the gate.
	TakenOverBy *gateHolder `json:"taken_over_by,omitempty"`
}

type gateHolder struct {
	RunID uuid.UUID `json:"run_id"`
	Seq   int64     `json:"seq"`
}

// gateEnd is how the span of a gate ends.
type gateEnd struct {
	at      time.Time
	message string
	outcome gateOutcome
}

// openGateSpan writes the span of a new gate.
func (t *Tx) openGateSpan(ctx context.Context, g *Gate) error {
	return t.putGateSpan(ctx, g, g.RequestedAt, t.gateEnd(g))
}

// updateGateSpans writes the spans of a gate that changed from before to g.
func (t *Tx) updateGateSpans(ctx context.Context, before, g *Gate) error {
	pending := before.Status == GateStatusPending
	if before.RunID == g.RunID && before.Seq == g.Seq {
		if !pending {
			return nil // a claim, or a claim that was given back
		}
		return t.putGateSpan(ctx, g, g.RequestedAt, t.gateEnd(g))
	}
	if pending {
		err := t.putGateSpan(ctx, before, before.RequestedAt, &gateEnd{
			at: t.now, message: "A later call took this request over.",
			outcome: gateOutcome{Status: gateTakenOver, TakenOverBy: &gateHolder{RunID: g.RunID, Seq: g.Seq}},
		})
		if err != nil {
			return err
		}
	}
	return t.putGateSpan(ctx, g, t.now, t.gateEnd(g))
}

// gateEnd returns how the span of g ends, or nil while g waits for a decision.
func (t *Tx) gateEnd(g *Gate) *gateEnd {
	d := g.Decision
	switch {
	case d != nil:
		status := GateStatusApproved
		if d.Verdict == GateVerdictReject {
			status = GateStatusRejected
		}
		return &gateEnd{at: d.DecidedAt, message: d.summary(), outcome: gateOutcome{
			Status: string(status), Verdict: d.Verdict, Actor: d.DecidedBy, Comment: d.Comment, Scope: d.Scope,
			CandidateSeq: d.CandidateSeq, EditedArguments: d.EditedInput != nil, DecidedAt: &d.DecidedAt,
		}}
	case g.Status == GateStatusPending:
		return nil
	case g.Status == GateStatusCancelled:
		return &gateEnd{
			at: t.now, message: "Cancelled before a decision.", outcome: gateOutcome{Status: string(GateStatusCancelled)},
		}
	}
	// Expired, also when a call that the gate allows on timeout consumed it.
	message := "Nobody decided in time, so the call is denied."
	if g.OnTimeout == GateTimeoutAllow {
		message = "Nobody decided in time, so the call is allowed."
	}
	return &gateEnd{at: g.ExpiresAt, message: message, outcome: gateOutcome{Status: string(GateStatusExpired)}}
}

// summary is the decision in one line, with the comment.
func (d *GateDecision) summary() string {
	var did string
	switch d.Verdict {
	case GateVerdictApprove:
		did = "Approved"
	case GateVerdictReject:
		did = "Rejected"
	case GateVerdictUseRecorded:
		did = "Recorded result chosen"
		if d.CandidateSeq != nil {
			did = "Recorded result of step " + strconv.FormatInt(*d.CandidateSeq, 10) + " chosen"
		}
	case GateVerdictSupplyResult:
		did = "Result supplied"
	case GateVerdictGoLive:
		did = "Run sent live"
	}
	did += " by " + d.DecidedBy
	if d.Comment != nil && *d.Comment != "" {
		did += ": " + *d.Comment
	}
	return did
}

// putGateSpan writes the span of g under the step that holds g. start counts only for a new span,
// and end is nil for one that stays open. A request that was denied, or that nobody answered, is no
// failure of the span: the step fails when its call is denied, and one failure must not count twice.
func (t *Tx) putGateSpan(ctx context.Context, g *Gate, start time.Time, end *gateEnd) error {
	st, err := t.Step(ctx, g.RunID, g.Seq)
	if err != nil {
		return fmt.Errorf("the span of gate %s: %w", g.ID, err)
	}
	run, err := t.Run(ctx, g.RunID)
	if err != nil {
		return fmt.Errorf("the span of gate %s: %w", g.ID, err)
	}
	params := enginesqlite.PutGateSpanParams{
		ID: uuid.Must(uuid.NewV7()), ProjectID: run.ProjectID, TraceID: run.TraceID, SpanID: gateSpanID(g),
		ParentSpanID: &st.SpanID, Name: strings.ReplaceAll(string(g.Kind), "_", " ") + ": " + st.CallName(),
		Status: spanRunning, StartTime: start.UnixMicro(), OutputTruncated: spanTruncated(SpanPayload{}), Now: t.now.UnixMicro(),
	}
	var c codec
	params.Input = c.encode(gateRequest{
		Kind: g.Kind, Server: g.Server, Tool: g.Tool, StepName: st.StepName, Candidates: g.Candidates,
		PolicyVersion: g.PolicyVersion, PolicyRule: g.PolicyRule, RequestedAt: g.RequestedAt, ExpiresAt: g.ExpiresAt,
		OnTimeout: g.OnTimeout,
	})
	params.Metadata = c.encode(map[string]any{"engine": map[string]any{
		"run_id": g.RunID, "seq": g.Seq, "gate_id": g.ID, "gate_kind": g.Kind,
	}})
	if c.err != nil {
		return fmt.Errorf("encode the span of gate %s: %w", g.ID, c.err)
	}
	if end != nil {
		// A decision that came before the adoption is older than the span.
		at := end.at
		if at.Before(start) {
			at = start
		}
		outcome, err := json.Marshal(end.outcome)
		if err != nil {
			return fmt.Errorf("encode the outcome of gate %s: %w", g.ID, err)
		}
		output := prepared(outcome).SpanPayload()
		params.Status, params.StatusMessage, params.EndTime = spanCompleted, &end.message, microsPtr(&at)
		params.Output, params.OutputTruncated = spanText(output.Data), spanTruncated(output)
		params.OutputOriginalSizeBytes, params.OutputTruncationReason = output.OriginalSize, output.Reason
	}
	if err := t.q.PutGateSpan(ctx, params); err != nil {
		return fmt.Errorf("write the span of gate %s: %w", g.ID, err)
	}
	return t.rollupSpan(ctx, run.TraceID, params.SpanID)
}

// gateSpanID returns the external id of the span of g under the step that holds it. It comes from
// the gate and the step, so that a later change of the gate finds the span.
func gateSpanID(g *Gate) string {
	sum := sha256.Sum256([]byte(g.ID.String() + " " + stepName(g.RunID, g.Seq)))
	return hex.EncodeToString(sum[:8])
}

// maxExpiredGates is how many gates one ExpireGates ends. After days without an owner thousands
// can be due, and every other write to the file waits for the transaction.
const maxExpiredGates = 100

// ExpireGates records that pending gates whose time passed are expired, the oldest expiry first, and
// ends their spans. It ends at most maxExpiredGates: NextGateExpiry is in the past while some are left.
func (t *Tx) ExpireGates(ctx context.Context) error {
	ids, err := t.q.ListExpiredGates(ctx, enginesqlite.ListExpiredGatesParams{Now: t.now.UnixMicro(), MaxGates: maxExpiredGates})
	if err != nil {
		return fmt.Errorf("list the expired gates: %w", err)
	}
	return t.endGates(ctx, ids, GateStatusExpired)
}

// endGates moves the pending gates with these ids to status.
func (t *Tx) endGates(ctx context.Context, ids []uuid.UUID, status GateStatus) error {
	for _, id := range ids {
		if _, err := t.UpdateGate(ctx, id, GateStatusPending, func(g *Gate) { g.Status = status }); err != nil {
			return err
		}
	}
	return nil
}

// NextGateExpiry returns when the next pending gate expires: a time in the past for one whose
// expiry ExpireGates did not record. It returns nil without a pending gate.
func (s *Store) NextGateExpiry(ctx context.Context) (*time.Time, error) {
	return read(ctx, s, nil, func(r reader) (*time.Time, error) {
		expiries, err := r.q.ListNextGateExpiry(ctx)
		if err != nil {
			return nil, fmt.Errorf("read the next expiry of a gate: %w", err)
		}
		if len(expiries) == 0 {
			return nil, nil
		}
		return fromMicrosPtr(&expiries[0]), nil
	})
}
