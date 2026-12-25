package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
)

const (
	defaultCodingCases = 50
	maxCodingCases     = 200
	maxCodingReason    = 500
	maxCodingSkill     = 64
	maxCodingDecided   = 1000
)

var codingSkillName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// ListCodingFindings handles GET /api/coding/findings.
func (s *Server) ListCodingFindings(w http.ResponseWriter, r *http.Request, params ListCodingFindingsParams) {
	if refusesListFilter(w, r) {
		return
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		filter := codingFilter(params.Project, params.Agent, params.Machine, params.From, params.To)
		outdated := db.IsOutdated()
		findings, err := db.FindingsOf(r.Context(), &filter)
		if err != nil {
			return nil, err
		}
		scope, err := s.scopeOf(r, db, nil)
		if err != nil {
			return nil, err
		}
		return CodingFindingList{Findings: mapAll(findings, findingIn(r.Context(), scope)), Outdated: outdated}, nil
	})
}

// GetCodingFinding handles GET /api/coding/findings/{id}.
func (s *Server) GetCodingFinding(w http.ResponseWriter, r *http.Request, id CodingFindingId, params GetCodingFindingParams) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		finding, err := db.Finding(r.Context(), id)
		if err != nil {
			return nil, err
		}
		cases, total, err := db.Cases(r.Context(), finding,
			int(normalizeLimit(params.Limit, defaultCodingCases, maxCodingCases)), max(0, valueOf(params.Offset)))
		if err != nil {
			return nil, err
		}
		scope, err := s.scopeOf(r, db, nil)
		if err != nil {
			return nil, err
		}
		return CodingFindingDetail{Finding: findingIn(r.Context(), scope)(finding), Cases: mapAll(cases, codingCase), CaseTotal: total}, nil
	})
}

// DecideCoding handles PUT /api/coding/decisions.
func (s *Server) DecideCoding(w http.ResponseWriter, r *http.Request) {
	var body CodingDecisionRequest
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	if len(body.Ids) == 0 || len(body.Ids) > maxCodingDecided {
		writeError(w, http.StatusBadRequest, "invalid_request", "ids has 1 to 1000 ids.")
		return
	}
	decision := &coding.Decision{State: coding.DecisionState(body.State), Skill: valueOf(body.Skill)}
	var ok bool
	switch decision.State {
	case coding.DecisionOpen, coding.DecisionApplied, coding.DecisionRejected:
		decision.Reason, ok = codingReason(w, body.Reason, decision.State == coding.DecisionRejected)
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "state is open, applied or rejected.")
	}
	if !ok {
		return
	}
	if decision.Skill != "" &&
		(decision.State != coding.DecisionApplied || len(decision.Skill) > maxCodingSkill || !codingSkillName.MatchString(decision.Skill)) {
		writeError(w, http.StatusBadRequest, "invalid_request",
			"skill goes with applied. It has small letters, digits and hyphens, at most 64 of them.")
		return
	}
	ids := mapAll(body.Ids, func(id *string) string { return answers.SubjectID(*id) })
	s.readCoding(w, func(db *coding.DB) (any, error) { return nil, db.Decide(r.Context(), ids, decision) })
}

// ReviewCodingFinding handles PUT /api/coding/findings/{id}/review.
func (s *Server) ReviewCodingFinding(w http.ResponseWriter, r *http.Request, id CodingFindingId) {
	var body CodingReviewRequest
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	review := coding.Review{Verdict: string(body.Verdict)}
	var ok bool
	switch body.Verdict {
	case "none":
		review.Verdict, ok = "", true
	case "right", "wrong":
		review.Reason, ok = codingReason(w, body.Reason, review.Verdict == "wrong")
	default:
		writeError(w, http.StatusBadRequest, "invalid_request", "verdict is none, right or wrong.")
	}
	if !ok {
		return
	}
	s.readCoding(w, func(db *coding.DB) (any, error) {
		finding, err := db.Review(r.Context(), id, review)
		if err != nil {
			return nil, err
		}
		scope, err := s.scopeOf(r, db, nil)
		if err != nil {
			return nil, err
		}
		return findingIn(r.Context(), scope)(finding), nil
	})
}

// codingReason checks what the user wrote, or writes why it cannot stay.
func codingReason(w http.ResponseWriter, text *string, needed bool) (reason string, ok bool) {
	reason = strings.TrimSpace(valueOf(text))
	switch {
	case reason == "" && needed:
		writeError(w, http.StatusBadRequest, "invalid_request", "This needs a reason.")
	case utf8.RuneCountInString(reason) > maxCodingReason:
		writeError(w, http.StatusBadRequest, "invalid_request", "The reason has more than 500 characters.")
	default:
		return reason, true
	}
	return "", false
}

// GetCodingDraft handles GET /api/coding/findings/{id}/drafts/{kind}.
func (s *Server) GetCodingDraft(w http.ResponseWriter, r *http.Request, id CodingFindingId, kind CodingDraftKind) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		draft, err := db.Draft(r.Context(), id, coding.DraftKind(kind))
		if err != nil {
			return nil, err
		}
		answer := CodingDraft{Kind: kind, Folder: draft.Folder}
		for _, file := range draft.Files {
			answer.Files = append(answer.Files, CodingDraftFile{Path: file.Path, Text: file.Text})
		}
		return answer, nil
	})
}

func codingDecision(d *coding.Decision) CodingDecision {
	return CodingDecision{
		State: CodingDecisionState(d.State), Reason: present(d.Reason), Skill: present(d.Skill), DecidedAt: present(d.At),
	}
}

// findingIn maps a finding, and says if Continua can write its change. scope has all projects.
func findingIn(ctx context.Context, scope *answers.SetupScope) func(*coding.Finding) CodingFinding {
	return func(f *coding.Finding) CodingFinding {
		mapped := codingFinding(f)
		if mapped.Change != nil {
			file, change := scope.FileForFinding(ctx, f), mapped.Change
			change.File, change.FileIsNew, change.Checkout = present(homePath(file.Path)), present(file.IsNew), codingCheckout(file.Checkout)
			change.CanAdd = change.File != nil
		}
		return mapped
	}
}

func codingFinding(f *coding.Finding) CodingFinding {
	mapped := CodingFinding{
		Id: f.ID, Kind: CodingFindingKind(f.Kind), Trial: f.Trial, Agent: CodingAgentId(f.Agent), Repository: codingRepository(&f.Repository),
		SessionCount: f.Sessions, FirstSeenAt: f.FirstSeen, LastSeenAt: f.LastSeen,
		DraftsOff: present(CodingFindingDraftsOff(f.DraftsOff)),
		Decision:  codingDecision(&f.Decision),
	}
	for _, kind := range f.Drafts() {
		mapped.Drafts = append(mapped.Drafts, CodingDraftKind(kind))
	}
	if f.Review.Verdict != "" {
		mapped.Review = &CodingReview{Verdict: CodingReviewVerdict(f.Review.Verdict), Reason: present(f.Review.Reason)}
	}
	if f.Change != "" {
		mapped.Change = &CodingChange{Text: f.Change, PutIn: answers.InstructionFile(f.Agent)}
	}
	if c := f.Comparison; c != nil {
		mapped.Comparison = &CodingComparison{
			Result: CodingComparisonResult(c.Result), Before: codingCheckCount(c.Before), After: codingCheckCount(c.After),
		}
	}
	if since := f.Since; since != nil {
		mapped.SinceChange = &CodingSinceChange{Sessions: since.Sessions, SessionsAgain: since.Again, SessionsWithSkill: since.WithSkill}
	}
	codingNumbers(&mapped, f)
	return mapped
}

// codingNumbers sets the object of the finding's kind.
func codingNumbers(mapped *CodingFinding, f *coding.Finding) {
	switch {
	case f.Unmarked != nil:
		mapped.UnmarkedFailures = &CodingUnmarkedFailures{
			Check: f.Unmarked.Check, Failed: f.Unmarked.Failed, Unmarked: f.Unmarked.Unmarked, FeedsPipe: f.Unmarked.FeedsPipe,
		}
	case f.WorkedInstead != nil:
		mapped.WorkedInstead = &CodingWorkedInstead{
			FailedCommand: f.WorkedInstead.Failed, FailedSessions: f.WorkedInstead.FailedSessions,
			WorkedCommand: f.WorkedInstead.Worked, WorkedSessions: f.WorkedInstead.WorkedSessions, Within: f.WorkedInstead.Within,
		}
	case f.Repeated != nil:
		mapped.Repeated = &CodingRepeated{Request: present(f.Repeated.Request), Times: f.Repeated.Times}
		if len(f.Repeated.Commands) > 0 {
			mapped.Repeated.Commands = &f.Repeated.Commands
		}
	case f.NotSeenAgain != nil:
		quiet := &CodingNotSeenAgain{
			Command: f.NotSeenAgain.Command, Failed: f.NotSeenAgain.Failed, SessionsSince: f.NotSeenAgain.SessionsSince,
		}
		for _, use := range f.NotSeenAgain.Sessions {
			quiet.Sessions = append(quiet.Sessions, CodingSessionUse{SessionId: use.SessionID, At: use.At, Failed: use.Failed})
		}
		mapped.NotSeenAgain = quiet
	}
}

func codingCheckCount(count coding.CheckCount) CodingCheckCount {
	return CodingCheckCount{Failed: count.Failed, Unmarked: count.Unmarked, Understood: count.Understood, Unknown: count.Unknown}
}

func codingCase(c *coding.Case) CodingFindingCase {
	return CodingFindingCase{
		Step: *codingStepRef(&c.Step), SessionTitle: present(c.SessionTitle), At: c.At, Command: present(c.Command),
		Evidence: present(c.Evidence), FeedsPipe: c.FeedsPipe, AfterChange: c.AfterChange,
	}
}
