package api

import (
	"net/http"
	"slices"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/price"
	"github.com/continua-ai/continua/internal/coding"
)

// mapAll maps every value. The result is never nil, so it encodes as a list.
func mapAll[From, To any](values []From, mapOne func(*From) To) []To {
	mapped := make([]To, len(values))
	for i := range values {
		mapped[i] = mapOne(&values[i])
	}
	return mapped
}

func valueOf[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}

// present returns nil for the zero value, which stands for an absent field.
func present[T comparable](value T) *T {
	var zero T
	if value == zero {
		return nil
	}
	return &value
}

func codingFacet(value *coding.FacetValue) CodingFacetValue {
	return CodingFacetValue{Value: value.Value, Label: present(value.Label), Count: value.Count}
}

// codingFilter returns what the query parameters of every list pick.
func codingFilter(projects *CodingProjects, agents *CodingAgents, machines *CodingMachines, from *CodingFrom, to *CodingTo) coding.Filter {
	filter := coding.Filter{Projects: valueOf(projects), Machines: valueOf(machines), From: valueOf(from), To: valueOf(to)}
	for _, agent := range valueOf(agents) {
		filter.Agents = append(filter.Agents, agentlog.Agent(agent))
	}
	return filter
}

// refusesListFilter answers a request that asks for the sessions with a problem, or of a model, where
// only the list of sessions can pick them: without it, the numbers would be those of all sessions.
func refusesListFilter(w http.ResponseWriter, r *http.Request) bool {
	for _, name := range []string{"problem", "model", "extension", "extension_kind"} {
		if r.URL.Query().Has(name) {
			writeError(w, http.StatusBadRequest, "invalid_request", "Only GET /api/coding/sessions takes "+name+".")
			return true
		}
	}
	return false
}

func codingRepository(repository *coding.Repository) CodingRepository {
	if repository.ID == "" {
		return CodingRepository{Id: coding.NoProject, Name: "No project"}
	}
	return CodingRepository{
		Id: repository.ID, Name: repository.Name, Path: present(homePath(repository.Path)),
		Parent: present(homePath(repository.Parent)), LastUsedAt: present(repository.LastUsed),
		Temporary: present(repository.Temporary),
	}
}

func codingTokens(tokens agentlog.Tokens) CodingTokens {
	return CodingTokens{Input: tokens.Input, CacheWrite: tokens.CacheWrite, CacheRead: tokens.CacheRead, Output: tokens.Output}
}

func codingCost(cost *coding.Cost) *CodingCost {
	if cost == nil {
		return nil
	}
	return &CodingCost{Usd: cost.Dollars, Partial: cost.Partial, PricesFrom: openapi_types.Date{Time: price.Date}}
}

func codingStepRef(ref *coding.StepRef) *CodingStepRef {
	if ref == nil {
		return nil
	}
	return &CodingStepRef{StepId: ref.ID, SessionId: ref.SessionID, SubagentId: present(ref.SubagentID), Seq: ref.Seq}
}

func codingFact(fact *coding.Fact) CodingFact {
	return CodingFact{
		Kind: CodingFactKind(fact.Kind), Count: present(fact.Count), DurationMs: present(fact.Duration.Milliseconds()),
		Shown: present(CodingFactShown(fact.Shown)), Label: present(fact.Label), Share: present(float32(fact.Share)), Step: codingStepRef(fact.Step),
	}
}

func (s *Server) codingSession(session *coding.Session) CodingSession {
	mapped := CodingSession{
		Id: session.ID, Agent: CodingAgentId(session.Agent), AgentVersion: present(session.AgentVersion),
		Title: present(session.Title), Branch: present(session.Branch),
		Repository: codingRepository(&session.Repository), Machine: CodingMachine{Id: session.Machine.ID, Name: session.Machine.Name},
		StartedAt: session.StartedAt, LastActivityAt: session.LastActivity, Live: session.Live,
		LengthMs: session.Length.Milliseconds(), Tokens: codingTokens(session.Tokens), EstimatedCost: codingCost(session.Cost),
		RequestCount: int(session.Requests), StepCount: int(session.Steps), SubagentCount: int(session.Subagents),
		Models: append([]string{}, session.Models...), Facts: mapAll(session.Facts, codingFact),
		NumbersChecked: s.codingChecked(session.Agent, session.Versions...), SourceMissing: present(session.SourceMissing),
	}
	if session.LongestCommand != nil {
		ms := session.LongestCommand.Milliseconds()
		mapped.LongestWaitMs = &ms
	}
	if session.Copy != nil {
		folder := codingRepository(session.Copy)
		mapped.Folder = &folder
	}
	if from := session.ContinuedFrom; from != nil {
		mapped.ContinuedFrom = &CodingSessionLink{
			SessionId: from.SessionID, Title: present(from.Title), InheritedSteps: int(from.InheritedSteps),
		}
	}
	if session.Found != nil {
		mapped.Found = &CodingFound{Total: session.Found.Total, Best: codingMatch(&session.Found.Best)}
	}
	return mapped
}

func codingMatch(match *coding.Match) CodingMatch {
	mapped := CodingMatch{
		In: CodingMatchIn(match.Role), Name: present(match.Name), RequestNumber: present(int(match.Request)),
		Before: match.Before, Text: match.Text, After: match.After,
	}
	if match.Step != nil {
		mapped.Step = codingStepRef(match.Step)
	}
	if match.Kind == agentlog.Answer && match.Role == agentlog.Output {
		mapped.In = CodingMatchInAnswer
	}
	return mapped
}

func codingRequest(request *coding.Request) CodingRequest {
	return CodingRequest{
		Id: request.ID, Number: int(request.Number), Prompt: present(request.Prompt), PromptCut: present(request.PromptCut),
		StartedAt: request.StartedAt, EndedAt: &request.EndedAt,
		LengthMs: request.Length.Milliseconds(), Tokens: codingTokens(request.Tokens),
		StepCount: int(request.Steps), FirstSeq: request.FirstSeq, Inherited: request.Inherited,
		Automatic: present(request.Automatic),
		Facts:     mapAll(request.Facts, codingFact),
	}
}

func codingSubagent(subagent *coding.Subagent) CodingSubagent {
	mapped := CodingSubagent{
		Id: subagent.ID, Name: present(subagent.Name), Task: present(subagent.Task), Model: present(subagent.Model),
		StartedAt: subagent.StartedAt, LengthMs: subagent.Length.Milliseconds(), Tokens: codingTokens(subagent.Tokens),
		StepCount: int(subagent.Steps), Facts: mapAll(subagent.Facts, codingFact),
	}
	if subagent.ParentStep != nil {
		mapped.ParentStep = codingStepRef(subagent.ParentStep)
		mapped.ParentSubagentId = present(subagent.ParentStep.SubagentID)
	}
	return mapped
}

func codingProblem(problem *coding.ProblemStep) CodingProblem {
	return CodingProblem{
		Kind: CodingProblemKind(problem.Problem), Step: *codingStepRef(&problem.Step), At: problem.At, Title: present(homePaths(problem.Title)),
	}
}

func codingStep(step *coding.Step) CodingStep {
	mapped := CodingStep{
		Id: step.Ref.ID, SessionId: step.Ref.SessionID, SubagentId: present(step.Ref.SubagentID), Seq: step.Ref.Seq,
		RequestId: present(step.RequestID), Kind: CodingStepKind(step.Kind), Name: step.Name, Title: present(homePaths(step.Title)),
		StartedAt: step.StartedAt, EndedAt: step.EndedAt, Mark: present(CodingMark(step.Mark)),
		Problem: present(CodingProblemKind(step.Problem)), StartedSubagentId: present(step.StartedSubagent),
		Inherited: step.Inherited, CountedIn: present(step.CountedIn), HasInput: step.HasInput, HasOutput: step.HasOutput,
	}
	if step.EndedAt != nil {
		ms := step.EndedAt.Sub(step.StartedAt).Milliseconds()
		mapped.LatencyMs = &ms
	}
	if step.Kind == agentlog.Answer {
		tokens := codingTokens(step.Tokens)
		mapped.Tokens, mapped.Model, mapped.EstimatedCost = &tokens, present(step.Name), codingCost(step.Cost)
	}
	if check := step.Check; check != nil {
		mapped.Check = &CodingCheck{
			Tool: check.Tool, Verdict: CodingCheckVerdict(check.Verdict), Evidence: present(check.Evidence),
			Unmarked: check.Unmarked, FeedsPipe: present(check.FeedsPipe),
		}
	}
	return mapped
}

func codingText(text *coding.Text) CodingText {
	mapped := CodingText{State: CodingTextState(text.State)}
	if text.State == "stored" {
		mapped.Text = &text.Text
		mapped.OriginalBytes, mapped.Cut, mapped.Masked = present(text.OriginalBytes), present(text.Cut), present(int(text.Masked))
	}
	return mapped
}

func codingExtension(extension *coding.Extension) CodingExtension {
	mapped := CodingExtension{
		Kind: CodingExtensionKind(extension.Kind), Name: extension.Name, ListedSessions: extension.ListedSessions,
		UsedSessions: extension.UsedSessions, Uses: int(extension.Uses), Failed: int(extension.Failed), LastUsedAt: present(extension.LastUsed),
		OnlyTemporary: present(extension.OnlyTemporary),
		UsesOverTime: mapAll(extension.OverTime, func(uses *coding.UsesAt) CodingUsesAt {
			return CodingUsesAt{At: uses.At, Uses: int(uses.Uses)}
		}),
		UsedBy: mapAll(extension.UsedBy, func(use *coding.ExtensionUse) CodingExtensionUse {
			return CodingExtensionUse{Agent: CodingAgentId(use.Agent), Model: present(use.Model), Uses: int(use.Uses)}
		}),
	}
	if len(extension.Tools) > 0 {
		tools := mapAll(extension.Tools, codingFacet)
		mapped.Tools = &tools
	}
	return mapped
}

func codingTool(tool *coding.ToolUse) CodingTool {
	mapped := CodingTool{
		Name: tool.Name, Agents: mapAll(tool.Agents, func(agent *agentlog.Agent) CodingAgentId { return CodingAgentId(*agent) }),
		Calls: int(tool.Calls), Failed: int(tool.Failed), WithoutResult: present(int(tool.WithoutResult)),
	}
	if tool.Median != nil {
		median := tool.Median.Milliseconds()
		mapped.MedianDurationMs = &median
	}
	return mapped
}

func codingFailingCommand(command *coding.CommandUse) CodingFailingCommand {
	last := &command.LastFailed
	return CodingFailingCommand{
		Name: command.Name, Runs: int(command.Runs), Failed: int(command.Failed), LastFailedAt: last.At,
		Proof: CodingProof{SessionId: last.Step.SessionID, Step: codingStepRef(&last.Step), At: last.At},
	}
}

// codingChecked reports whether the reader was checked with all these versions of the agent.
func (s *Server) codingChecked(agent agentlog.Agent, versions ...string) bool {
	for _, history := range s.coding.Histories() {
		if history.Agent() == agent {
			return !slices.ContainsFunc(versions, func(version string) bool { return !history.Checked(version) })
		}
	}
	return false
}
