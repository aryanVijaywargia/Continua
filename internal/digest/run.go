package digest

import (
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/engine/journal"
)

const (
	// maxFirstCalls and maxLastCalls are the calls that the outline of a run keeps from
	// its start and from its end.
	maxFirstCalls = 2
	maxLastCalls  = 6
	// maxNotableCalls bounds the calls that need a look. It has room for one of each callKind.
	maxNotableCalls = 8
)

// RunInput is what the digest of an engine run reads: its journal rows, and the name of
// its trace.
type RunInput struct {
	Run       *journal.RunDetail
	TraceName string
	Now       time.Time
	// Redact is that of Input.
	Redact func(string) string
}

// RunDigest is the outline of one engine run.
type RunDigest struct {
	// Name and TraceName are cut when they are long.
	Name, TraceName string
	// Duration is the time that the run took, or has taken so far, and 0 when a clock went
	// back.
	Duration time.Duration
	Totals   RunTotals
	// Failure is nil unless the run failed.
	Failure *RunFailure
	// NotableCalls are the calls that need a look, the most important kind first.
	NotableCalls []CallFinding
	// Calls are the first and the last calls of the run, and CallsOmitted counts the ones
	// between them.
	Calls        []CallFinding
	CallsOmitted int
}

// RunTotals counts the calls and the gates of a run.
type RunTotals struct {
	Calls, Writes                    int
	Failed, InDoubt, Open, Abandoned int
	Resumed, Replayed, Diverged      int
	Gates, PendingGates              int
	// Undo counts the calls by undo state, without UndoStateNone.
	Undo map[journal.UndoState]int
}

// RunFailure is how a run failed.
type RunFailure struct {
	ErrorPreview string
	// LastFailedSeq is the last call that failed, or nil. The run can have failed for
	// another reason.
	LastFailedSeq *int64
}

// CallFinding is a call in the digest of a run.
type CallFinding struct {
	Step *journal.Step
	// Name is the name of the call's span, cut when it is long.
	Name string
	// Duration is nil for a call whose end nobody knows.
	Duration     *time.Duration
	ErrorPreview string
	// Gate is the gate that the call waited on, or nil.
	Gate *GateFinding
}

// GateFinding is a gate in the digest of a run, with its texts cut.
type GateFinding struct {
	Gate                           *journal.Gate
	PolicyRule, Comment, DecidedBy string
}

// callKind is why a call needs a look. The smallest one is the most important.
type callKind int

const (
	callLastFailure callKind = iota
	callInDoubt
	callFailed
	callOpen
	callDiverged
	callGated
	callUndo
	callPlain
)

type runAnalyzer struct {
	in    *RunInput
	gates map[uuid.UUID]*journal.Gate
	RunDigest
}

// BuildRun returns the outline of a run.
func BuildRun(in *RunInput) *RunDigest {
	run := in.Run
	a := &runAnalyzer{in: in, gates: make(map[uuid.UUID]*journal.Gate, len(run.Gates))}
	a.Name, a.TraceName = a.cutName(run.Name), a.cutName(in.TraceName)
	end := in.Now
	if run.EndedAt != nil {
		end = *run.EndedAt
	}
	a.Duration = max(end.Sub(run.CreatedAt), 0)
	for i := range run.Gates {
		gate := &run.Gates[i]
		a.gates[gate.ID] = gate
		if gate.Status == journal.GateStatusPending {
			a.Totals.PendingGates++
		}
	}
	a.Totals.Gates = len(run.Gates)
	a.Totals.Undo = map[journal.UndoState]int{}
	for i := range run.Steps {
		a.count(&run.Steps[i])
	}
	if run.Status == journal.RunStatusFailed {
		a.Failure = &RunFailure{ErrorPreview: a.preview(run.Error)}
		for i := range slices.Backward(run.Steps) {
			if callFails(&run.Steps[i]) {
				a.Failure.LastFailedSeq = &run.Steps[i].Seq
				break
			}
		}
	}
	a.NotableCalls = a.notableCalls()
	last := max(len(run.Steps)-maxLastCalls, 0)
	first := min(maxFirstCalls, last)
	a.CallsOmitted = last - first
	a.Calls = make([]CallFinding, 0, first+len(run.Steps)-last)
	for i := range run.Steps {
		if i < first || i >= last {
			a.Calls = append(a.Calls, a.finding(&run.Steps[i]))
		}
	}
	return &a.RunDigest
}

// callFails reports a call that failed or returned an error result. One that its caller
// gave up, or whose outcome nobody knows, did neither.
func callFails(st *journal.Step) bool {
	return st.Status == journal.StepStatusFailed || st.IsError
}

// callIsOpen reports a call that still waits for its outcome.
func callIsOpen(st *journal.Step) bool {
	switch st.Status {
	case journal.StepStatusRunning, journal.StepStatusAwaitingGate, journal.StepStatusPending:
		return true
	}
	return false
}

func (a *runAnalyzer) count(st *journal.Step) {
	t := &a.Totals
	t.Calls++
	tally := func(counter *int, counts bool) {
		if counts {
			*counter++
		}
	}
	tally(&t.Writes, st.Effect == journal.StepEffectWrite)
	tally(&t.Failed, callFails(st))
	tally(&t.InDoubt, st.Status == journal.StepStatusInDoubt)
	tally(&t.Open, callIsOpen(st))
	tally(&t.Abandoned, st.Status == journal.StepStatusAbandoned)
	tally(&t.Resumed, st.Resumed)
	tally(&t.Replayed, st.Status == journal.StepStatusReplayed)
	tally(&t.Diverged, st.Diverged)
	if st.UndoState != journal.UndoStateNone {
		t.Undo[st.UndoState]++
	}
}

// kind returns the most important reason to look at a call.
func (a *runAnalyzer) kind(st *journal.Step) callKind {
	switch {
	case a.Failure != nil && a.Failure.LastFailedSeq != nil && *a.Failure.LastFailedSeq == st.Seq:
		return callLastFailure
	case st.Status == journal.StepStatusInDoubt:
		return callInDoubt
	case callFails(st):
		return callFailed
	case callIsOpen(st):
		return callOpen
	case st.Diverged:
		return callDiverged
	case st.GateID != nil:
		return callGated
	case st.Kind == journal.StepKindUndo, st.UndoState == journal.UndoStateFailed, st.UndoState == journal.UndoStateDone:
		return callUndo
	}
	return callPlain
}

// notableCalls returns the first call of each kind, so that many failed calls do not hide
// a call of another kind, and then more calls by kind while there is room.
func (a *runAnalyzer) notableCalls() []CallFinding {
	var byKind [callPlain][]*journal.Step
	for i := range a.in.Run.Steps {
		st := &a.in.Run.Steps[i]
		if kind := a.kind(st); kind != callPlain {
			byKind[kind] = append(byKind[kind], st)
		}
	}
	room := maxNotableCalls
	for _, steps := range byKind {
		room -= min(len(steps), 1)
	}
	findings := []CallFinding{}
	for _, steps := range byKind {
		more := min(max(len(steps)-1, 0), room)
		room -= more
		for _, st := range steps[:min(len(steps), 1+more)] {
			findings = append(findings, a.finding(st))
		}
	}
	return findings
}

func (a *runAnalyzer) finding(st *journal.Step) CallFinding {
	finding := CallFinding{Step: st, Name: a.cutName(stepName(st)), Duration: a.duration(st), ErrorPreview: a.preview(st.Error)}
	if st.GateID == nil || a.gates[*st.GateID] == nil {
		return finding // a retried call took the gate over
	}
	gate := a.gates[*st.GateID]
	finding.Gate = &GateFinding{Gate: gate, PolicyRule: a.cutName(deref(gate.PolicyRule))}
	if decision := gate.Decision; decision != nil {
		finding.Gate.Comment = a.preview(decision.Comment)
		finding.Gate.DecidedBy = a.cutName(decision.DecidedBy)
	}
	return finding
}

func (a *runAnalyzer) duration(st *journal.Step) *time.Duration {
	var took time.Duration
	switch {
	case st.StartedAt == nil:
		return nil
	case st.EndedAt != nil:
		took = st.EndedAt.Sub(*st.StartedAt)
	case st.Status == journal.StepStatusRunning:
		took = a.in.Now.Sub(*st.StartedAt)
	default:
		return nil
	}
	took = max(took, 0)
	return &took
}

func (a *runAnalyzer) cutName(name string) string {
	return shorten(a.redact(name), maxNameLength)
}

func (a *runAnalyzer) preview(text *string) string {
	return errorPreview(a.redact(deref(text)))
}

func (a *runAnalyzer) redact(text string) string {
	if a.in.Redact == nil {
		return text
	}
	return a.in.Redact(text)
}

// stepName returns the name that the call's span has.
func stepName(st *journal.Step) string {
	switch {
	case st.StepName != nil:
		return *st.StepName
	case st.Server != nil && st.Tool != nil:
		return *st.Server + "/" + *st.Tool
	case st.Tool != nil:
		return *st.Tool
	}
	return string(st.Kind)
}

func deref(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}
