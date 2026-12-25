package api

import (
	"context"
	"net/http"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
)

const (
	defaultCodingClaims = 50
	maxCodingClaims     = 200
)

// GetCodingOverview handles GET /api/coding/overview.
func (s *Server) GetCodingOverview(w http.ResponseWriter, r *http.Request, params GetCodingOverviewParams) {
	if refusesListFilter(w, r) {
		return
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		filter := codingFilter(params.Project, params.Agent, params.Machine, params.From, params.To)
		withClaims := params.Claims == nil || *params.Claims
		var overview *answers.Overview
		var err error
		if withClaims {
			overview, err = answers.Summarize(r.Context(), db, s.setupScope(), &filter)
		} else {
			overview, err = answers.Count(r.Context(), db, &filter)
		}
		if err != nil {
			return nil, err
		}
		mapped := codingOverview(overview)
		if withClaims {
			scope, err := s.scopeOf(r, db, nil)
			if err != nil {
				return nil, err
			}
			claims := mapAll(overview.Claims, claimIn(r.Context(), scope))
			mapped.Claims, mapped.ClaimTotal = &claims, &overview.ClaimTotal
		}
		return mapped, nil
	})
}

// ListCodingClaims handles GET /api/coding/claims.
//
//nolint:gocritic // hugeParam: ServerInterface takes the parameters by value.
func (s *Server) ListCodingClaims(w http.ResponseWriter, r *http.Request, params ListCodingClaimsParams) {
	if refusesListFilter(w, r) {
		return
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		filter := codingFilter(params.Project, params.Agent, params.Machine, params.From, params.To)
		kinds := mapAll(valueOf(params.Kind), func(kind *CodingClaimKind) string { return string(*kind) })
		outdated := db.IsOutdated()
		var claims []answers.Claim
		var err error
		if valueOf(params.Decided) {
			claims, err = answers.Decided(r.Context(), db, &filter, kinds...)
		} else {
			claims, err = answers.Claims(r.Context(), db, s.setupScope(), &filter, kinds...)
		}
		if err != nil {
			return nil, err
		}
		if valueOf(params.Grouped) {
			claims = answers.Grouped(claims)
		}
		limit := int(normalizeLimit(params.Limit, defaultCodingClaims, maxCodingClaims))
		scope, err := s.scopeOf(r, db, nil)
		if err != nil {
			return nil, err
		}
		off, err := answers.ServersOff(r.Context(), db, scope, claims)
		if err != nil {
			return nil, err
		}
		mapped := mapAll(claims[:min(limit, len(claims))], claimIn(r.Context(), scope))
		for i := range mapped {
			if server, ok := off[mapped[i].Id]; ok {
				mapped[i].SwitchOff = &CodingServerOff{Change: server.Change, AllProjects: server.AllProjects}
			}
		}
		return CodingClaimList{Claims: mapped, Total: len(claims), Outdated: outdated}, nil
	})
}

// GetCodingClaim handles GET /api/coding/claims/{id}.
func (s *Server) GetCodingClaim(w http.ResponseWriter, r *http.Request, id string, params GetCodingClaimParams) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		claim, err := answers.FindClaim(r.Context(), db, s.setupScope(), id)
		if err != nil {
			return nil, err
		}
		cases, total, err := claim.Cases(r.Context(), db,
			int(normalizeLimit(params.Limit, defaultCodingCases, maxCodingCases)), max(0, valueOf(params.Offset)))
		if err != nil {
			return nil, err
		}
		scope, err := s.scopeOf(r, db, nil)
		if err != nil {
			return nil, err
		}
		return CodingClaimDetail{Claim: claimIn(r.Context(), scope)(claim), Cases: mapAll(cases, codingClaimCase), CaseTotal: total}, nil
	})
}

func codingOverview(overview *answers.Overview) CodingOverview {
	mapped := CodingOverview{
		Done: CodingDone{
			Total: codingTotals(&overview.Total),
			ByAgent: mapAll(overview.ByAgent, func(part *answers.Part) CodingAgentPart {
				return CodingAgentPart{Agent: CodingAgentId(part.Agent), Totals: codingTotals(&part.Totals)}
			}),
			ByProject: mapAll(overview.ByProject, func(part *answers.Part) CodingProjectPart {
				return CodingProjectPart{Repository: codingRepository(&part.Repository), Totals: codingTotals(&part.Totals)}
			}),
			ByModel: mapAll(overview.ByModel, func(part *answers.Part) CodingModelPart {
				return CodingModelPart{Model: part.Model, FirstSeenAt: part.FirstSeen, Totals: codingTotals(&part.Totals)}
			}),
			ByDay: mapAll(overview.ByDay, func(part *answers.Part) CodingDayPart {
				return CodingDayPart{
					Day: openapi_types.Date{Time: part.Day}, Totals: codingTotals(&part.Totals),
					LastSessions: part.Last.Sessions, LastWithProblems: part.Last.WithProblems,
				}
			}),
		},
		Weeks: mapAll(overview.Weeks, func(week *answers.Week) CodingWeek {
			return CodingWeek{
				From: week.From, To: week.To, Sessions: week.Sessions, WithProblems: week.WithProblems,
				NewModels: mapAll(week.NewModels, codingModelUse),
			}
		}),
		NotCovered: append([]string{}, overview.NotCovered...), ReadUpTo: present(overview.ReadUpTo),
	}
	mapped.Wrong.Sessions = overview.Total.WithProblems
	mapped.Wrong.Kinds = mapAll(overview.Problems, func(problem *answers.ProblemCount) CodingProblemCount {
		return CodingProblemCount{Kind: CodingFactKind(problem.Kind), Sessions: problem.Sessions, Times: problem.Times}
	})
	mapped.Spent.Tokens, mapped.Spent.SessionsWithoutTokens = codingTokens(overview.Total.Tokens), overview.WithoutTokens
	spentOn := func(spent coding.SpentOn) CodingSpentOn {
		part := CodingSpentOn{Tokens: spent.Tokens}
		if spent.Nanos != 0 || spent.Tokens == 0 && overview.Total.Spent.Nanos != 0 {
			usd := float64(spent.Nanos) / 1e9
			part.Usd = &usd
		}
		return part
	}
	mapped.Spent.ByPurpose = mapAll(answers.Purposes(&overview.For), func(purpose *answers.Purpose) CodingPurposePart {
		return CodingPurposePart{Purpose: CodingPurposePartPurpose(purpose.Name), Spent: spentOn(purpose.SpentOn)}
	})
	mapped.Spent.LongConversations = spentOn(overview.For.Long)
	if overview.Previous != nil {
		past := overview.Previous
		previous := codingTotals(&past.Totals)
		mapped.Previous = &CodingPreviousTotals{
			From: past.From, To: past.To,
			Sessions: previous.Sessions, WithProblems: previous.WithProblems, ActiveMs: previous.ActiveMs, Tokens: previous.Tokens,
			EstimatedCost: previous.EstimatedCost, WithoutResults: previous.WithoutResults,
		}
	}
	return mapped
}

func codingTotals(totals *answers.Totals) CodingTotals {
	return CodingTotals{
		Sessions: totals.Sessions, WithProblems: totals.WithProblems, ActiveMs: totals.Active.Milliseconds(),
		Tokens: codingTokens(totals.Tokens), EstimatedCost: codingCost(totals.Spent.Cost()),
		WithoutResults: present(totals.WithoutResults),
	}
}

// claimIn maps a claim, and says if Continua can write its change. scope has all projects.
func claimIn(ctx context.Context, scope *answers.SetupScope) func(*answers.Claim) CodingClaim {
	return func(claim *answers.Claim) CodingClaim {
		mapped := codingClaim(claim)
		file := scope.FileFor(ctx, claim)
		mapped.File, mapped.FileIsNew, mapped.Checkout = present(homePath(file.Path)), present(file.IsNew), codingCheckout(file.Checkout)
		mapped.CanAdd = mapped.File != nil
		if scope.CanWrite(claim) {
			mapped.CanWrite = present(true)
		}
		return mapped
	}
}

func codingCheckout(checkout *coding.Checkout) *CodingCheckout {
	if checkout == nil {
		return nil
	}
	return &CodingCheckout{Branch: present(checkout.Branch), HasWorktrees: checkout.Worktrees}
}

func codingClaim(claim *answers.Claim) CodingClaim {
	mapped := CodingClaim{
		Id: claim.ID, Kind: CodingClaimKind(claim.Kind), Says: homePaths(claim.Says), Agent: CodingAgentId(claim.Agent),
		Scope: CodingClaimScopeSetup, Times: claim.Times, Sessions: claim.Sessions, OfSessions: claim.OfSessions,
		FirstSeenAt: claim.FirstSeen, LastSeenAt: claim.LastSeen, StillTrue: CodingClaimStillTrue(claim.StillTrue),
		Proof: mapAll(claim.Proof, codingProof),
		Next:  homePaths(claim.Next), Change: present(homePaths(claim.Change)), Where: present(claim.Where), FindingId: present(claim.FindingID),
		Extension: codingClaimExtension(claim.Extension),
	}
	if len(claim.SameChange) > 0 {
		same := mapAll(claim.SameChange, func(other *answers.Claim) CodingSameChange {
			return CodingSameChange{
				Id: other.ID, About: homePaths(other.About()), FindingId: present(other.FindingID), Extension: codingClaimExtension(other.Extension),
			}
		})
		mapped.SameChange = &same
	}
	if claim.Decision.State != "" {
		decision := codingDecision(&claim.Decision)
		mapped.Decision = &decision
	}
	if !claim.Setup {
		repository := codingRepository(&claim.Repository)
		mapped.Scope, mapped.Repository = CodingClaimScopeProject, &repository
	}
	return mapped
}

func codingClaimExtension(extension *answers.Extension) *CodingClaimExtension {
	if extension == nil {
		return nil
	}
	return &CodingClaimExtension{Kind: CodingClaimExtensionKind(extension.Kind), Name: extension.Name}
}

func codingClaimCase(c *coding.Case) CodingClaimCase {
	return CodingClaimCase{
		SessionId: c.Step.SessionID, Step: codingCaseStep(&c.Step), SessionTitle: present(c.SessionTitle), At: c.At,
		Command: present(homePaths(c.Command)), Evidence: present(homePaths(c.Evidence)),
	}
}

// codingCaseStep returns nil for a case that is a whole session.
func codingCaseStep(step *coding.StepRef) *CodingStepRef {
	if step.ID == "" {
		return nil
	}
	return codingStepRef(step)
}

func codingProof(proof *coding.Proof) CodingProof {
	return CodingProof{SessionId: proof.Step.SessionID, Step: codingCaseStep(&proof.Step), At: proof.At}
}
