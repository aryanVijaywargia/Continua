package api

import (
	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// The journal's rows as the contract's types.

func traceContextFromAPI(tc *TraceContext) *calls.TraceContext {
	if tc == nil {
		return nil
	}
	out := &calls.TraceContext{Traceparent: tc.Traceparent}
	if tc.Baggage != nil {
		out.Baggage = *tc.Baggage
	}
	return out
}

func runToAPI(run *journal.Run) Run {
	out := Run{
		Id:               run.ID,
		ProjectId:        run.ProjectID,
		Origin:           RunOrigin(run.Origin),
		Name:             run.Name,
		RunKey:           run.RunKey,
		Status:           RunStatus(run.Status),
		Mode:             RunMode(run.Mode),
		SourceRunId:      run.SourceRunID,
		ReplayThroughSeq: run.ReplayThroughSeq,
		ReplayReleased:   run.ReplayReleased,
		CaptureGroup:     run.CaptureGroup,
		PolicyVersion:    run.PolicyVersion,
		ToolCatalogRef:   payloadRefToAPI(run.ToolCatalog),
		TraceId:          run.TraceID,
		SessionId:        run.SessionID,
		Output:           payloadRefToAPI(run.Output),
		Error:            run.Error,
		CreatedAt:        run.CreatedAt,
		UpdatedAt:        run.UpdatedAt,
		EndedAt:          run.EndedAt,
		LastCallAt:       run.LastCallAt,
	}
	if run.Launch != nil {
		out.Launch = &RunLaunch{Argv: run.Launch.Argv, Cwd: run.Launch.Cwd}
	}
	if len(run.Overrides) > 0 {
		overrides := make([]RunOverride, len(run.Overrides))
		for i := range run.Overrides {
			overrides[i] = RunOverride{Seq: run.Overrides[i].Seq, Output: *payloadRefToAPI(&run.Overrides[i].Output)}
		}
		out.Overrides = &overrides
	}
	return out
}

// runDetail is the contract's RunDetail. The generated type repeats the fields of Run.
type runDetail struct {
	Run
	Steps []RunStep `json:"steps"`
	Gates []Gate    `json:"gates"`
}

func runDetailToAPI(detail *journal.RunDetail) runDetail {
	out := runDetail{
		Run:   runToAPI(&detail.Run),
		Steps: make([]RunStep, len(detail.Steps)),
		Gates: make([]Gate, len(detail.Gates)),
	}
	for i := range detail.Steps {
		out.Steps[i] = stepToAPI(&detail.Steps[i])
	}
	for i := range detail.Gates {
		out.Gates[i] = gateToAPI(&detail.Gates[i])
	}
	return out
}

// dropValues leaves out the inline values: each PayloadRef keeps its size and its hash.
func (d *runDetail) dropValues() {
	refs := []*PayloadRef{d.ToolCatalogRef, d.Output}
	if d.Overrides != nil {
		for i := range *d.Overrides {
			refs = append(refs, &(*d.Overrides)[i].Output)
		}
	}
	for i := range d.Steps {
		st := &d.Steps[i]
		refs = append(refs, st.Input, st.EffectiveInput, st.Output)
		if st.UndoSpec != nil {
			refs = append(refs, st.UndoSpec.Args)
		}
	}
	for i := range d.Gates {
		g := &d.Gates[i]
		refs = append(refs, g.Input)
		if g.Decision != nil {
			refs = append(refs, g.Decision.EditedArgs, g.Decision.Result)
		}
	}
	for _, ref := range refs {
		if ref != nil {
			ref.Value = nil
		}
	}
}

func stepToAPI(st *journal.Step) RunStep {
	out := RunStep{
		RunId:           st.RunID,
		Seq:             st.Seq,
		StepKey:         st.StepKey,
		PassId:          st.PassID,
		Kind:            StepKind(st.Kind),
		Server:          st.Server,
		Tool:            st.Tool,
		StepName:        st.StepName,
		ArgsHash:        st.ArgsHash,
		Effect:          StepEffect(st.Effect),
		Status:          StepStatus(st.Status),
		Input:           payloadRefToAPI(st.Input),
		EffectiveInput:  payloadRefToAPI(st.EffectiveInput),
		Output:          payloadRefToAPI(st.Output),
		IsError:         st.IsError,
		Error:           st.Error,
		Attempt:         int32(st.Attempt),
		ClientCallId:    st.ClientCallID,
		ExecutorId:      st.ExecutorID,
		Resumed:         &st.Resumed,
		Diverged:        st.Diverged,
		CompensatesSeq:  st.CompensatesSeq,
		CompletionOrder: st.CompletionOrder,
		UndoState:       UndoState(st.UndoState),
		UndoSpec:        undoSpecToAPI(st.UndoSpec),
		PolicyVersion:   st.PolicyVersion,
		PolicyRule:      st.PolicyRule,
		SpanId:          st.SpanID,
		StartedAt:       st.StartedAt,
		EndedAt:         st.EndedAt,
	}
	if st.Occurrence != nil {
		occurrence := int32(*st.Occurrence)
		out.Occurrence = &occurrence
	}
	if st.SourceRunID != nil && st.SourceSeq != nil {
		out.Source = &StepRef{RunId: *st.SourceRunID, Seq: *st.SourceSeq}
	}
	if st.GateID != nil {
		id := st.GateID.String()
		out.GateId = &id
	}
	return out
}

func undoSpecToAPI(spec *journal.UndoSpec) *UndoSpec {
	if spec == nil {
		return nil
	}
	return &UndoSpec{
		Server:        stringPtr(spec.Server),
		Tool:          stringPtr(spec.Tool),
		Args:          payloadRefToAPI(spec.Args),
		Idempotent:    spec.Idempotent,
		Instruction:   stringPtr(spec.Instruction),
		Reason:        stringPtr(spec.Reason),
		PolicyVersion: spec.PolicyVersion,
		PolicyRule:    stringPtr(spec.PolicyRule),
	}
}

func gateToAPI(g *journal.Gate) Gate {
	out := Gate{
		Id:            g.ID.String(),
		Kind:          GateKind(g.Kind),
		Status:        GateStatus(g.Status),
		RunId:         g.RunID,
		Seq:           g.Seq,
		OriginRunId:   g.OriginRunID,
		Server:        g.Server,
		Tool:          g.Tool,
		ArgsHash:      g.ArgsHash,
		Input:         payloadRefToAPI(g.Input),
		PolicyVersion: g.PolicyVersion,
		PolicyRule:    g.PolicyRule,
		OnTimeout:     GateTimeoutAction(g.OnTimeout),
		RequestedAt:   g.RequestedAt,
		ExpiresAt:     g.ExpiresAt,
	}
	if len(g.Candidates) > 0 {
		out.Candidates = &g.Candidates
	}
	if d := g.Decision; d != nil {
		out.Decision = &GateDecision{
			DecisionId:   d.ID,
			Verdict:      GateVerdict(d.Verdict),
			Scope:        GateScope(d.Scope),
			EditedArgs:   payloadRefToAPI(d.EditedInput),
			Result:       payloadRefToAPI(d.SuppliedOutput),
			CandidateSeq: d.CandidateSeq,
			Comment:      d.Comment,
			DecidedBy:    d.DecidedBy,
			DecidedAt:    d.DecidedAt,
		}
	}
	return out
}

func payloadRefToAPI(ref *journal.PayloadRef) *PayloadRef {
	if ref == nil {
		return nil
	}
	out := &PayloadRef{SizeBytes: ref.Size}
	if ref.Truncated {
		out.Truncated = &ref.Truncated
	}
	if ref.SHA256 != "" {
		out.Sha256 = &ref.SHA256
	} else {
		out.Value = ref.Value
	}
	return out
}

// answerToAPI writes only the fields that the contract has for the answer's action.
func answerToAPI(a *calls.Answer) CallBeginResponse {
	st := &a.Step
	out := CallBeginResponse{
		RunId: st.RunID, Seq: st.Seq, StepKey: st.StepKey, SpanId: st.SpanID, Action: CallAction(a.Action),
		Effect: StepEffect(st.Effect), EndedAt: st.EndedAt,
	}
	if a.Action == calls.ActionExecute || a.Action == calls.ActionReplay || a.Recorded {
		out.ArgsEdited = trueOrNil(st.EffectiveInput != nil)
	}
	switch a.Action {
	case calls.ActionExecute:
		key := calls.IdempotencyKey(st)
		out.IdempotencyKey, out.EffectiveArgs = &key, a.Value
		if a.Gate != nil {
			gate := gateToAPI(a.Gate)
			out.Gate = &gate
		}
	case calls.ActionReplay:
		diverged := st.Resumed && st.Diverged
		out.Result, out.IsError, out.Resumed, out.Diverged = a.Value, &st.IsError, &st.Resumed, &diverged
		if a.Reason != "" {
			out.Reason = &a.Reason
		}
		out.Source = &StepRef{RunId: st.RunID, Seq: st.Seq}
		if st.SourceRunID != nil && st.SourceSeq != nil {
			out.Source = &StepRef{RunId: *st.SourceRunID, Seq: *st.SourceSeq}
		}
		if st.Output.Truncated {
			out.Truncated = &st.Output.Truncated
		}
	case calls.ActionWait:
		gate := gateToAPI(a.Gate)
		holdFor := a.HoldFor.Milliseconds()
		out.Gate, out.HoldForMs = &gate, &holdFor
	case calls.ActionDeny:
		out.Reason = &a.Reason
		if a.Recorded {
			out.Recorded = &a.Recorded
		}
		if a.Gate != nil {
			gate := gateToAPI(a.Gate)
			out.Gate = &gate
		}
	}
	return out
}
