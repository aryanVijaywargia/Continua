package api

import (
	"net/http"
	"path/filepath"
	"strings"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
)

// ListCodingSharedSetups handles GET /api/coding/shared-setup.
func (s *Server) ListCodingSharedSetups(w http.ResponseWriter, r *http.Request) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		scope, err := s.scopeOf(r, db, nil)
		if err != nil {
			return nil, err
		}
		setups, err := answers.SharedSetups(r.Context(), db, scope)
		if err != nil {
			return nil, err
		}
		return CodingSharedSetupList{Projects: mapAll(setups, codingSharedSetup)}, nil
	})
}

// GetCodingSharedSetup handles GET /api/coding/shared-setup/{project}.
func (s *Server) GetCodingSharedSetup(w http.ResponseWriter, r *http.Request, project string) {
	s.withSharedSetup(w, r, project, func(_ *coding.DB, setup *answers.SharedSetup) (any, error) {
		mapped := codingSharedSetup(setup)
		rules := mapAll(setup.Rules.Rules, codingSharedRule)
		pairs := mapAll(setup.Rules.Pairs, func(pair *agentsetup.RulePair) CodingRulePair {
			return CodingRulePair{Id: pair.ID(), Claude: pair.Claude, Shared: pair.Shared}
		})
		mapped.Rules, mapped.Pairs = &rules, &pairs
		if setup.Rules.State != agentsetup.SharedByTool {
			near := setup.Rules.Nearby(r.Context())
			mapped.Nearby = &CodingSharedNearby{
				HasLocal: near.HasLocal, HasSecond: near.HasSecond, RuleFiles: near.Rules, OnlyHere: near.OnlyHere,
				Folders: mapAll(near.Folders, func(folder *string) string { return filepath.ToSlash(*folder) }),
			}
		}
		return mapped, nil
	})
}

// PlanCodingSharedSetup handles POST /api/coding/shared-setup/{project}/plan.
func (s *Server) PlanCodingSharedSetup(w http.ResponseWriter, r *http.Request, project string) {
	var body CodingSharedChoices
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	choices, ok := sharedChoices(w, &body)
	if !ok {
		return
	}
	s.withSharedSetup(w, r, project, func(_ *coding.DB, setup *answers.SharedSetup) (any, error) {
		plan, err := setup.Plan(choices)
		if err != nil {
			return nil, err
		}
		hide := func(text string) string {
			for i := range setup.Rules.Rules {
				if rule := &setup.Rules.Rules[i]; rule.HasSecret {
					for _, end := range []string{"\n", "\r\n"} {
						text = strings.ReplaceAll(text, strings.ReplaceAll(rule.Text, "\n", end), ruleText(rule))
					}
				}
			}
			return withoutSecrets(text)
		}
		inGit := agentsetup.InGit(r.Context(), mapAll(plan.Files, func(file *agentsetup.Replacement) string { return file.File }))
		return CodingSharedPlan{
			All: plan.All, OnlyClaude: plan.Claude, OnlyOthers: plan.Others, Moved: plan.Moved, TooLong: plan.TooLong, Token: plan.Token,
			Open: append([]string{}, plan.Open...),
			Files: mapAll(plan.Files, func(file *agentsetup.Replacement) CodingSharedFile {
				mapped := CodingSharedFile{Path: insideOf(setup.Project.Path, file.File), After: hide(*file.After)}
				if file.Before != nil {
					before, has := hide(*file.Before), inGit[file.File]
					mapped.Before, mapped.InGit = &before, &has
				}
				return mapped
			}),
		}, nil
	})
}

// ChangeCodingSharedSetup handles PUT /api/coding/shared-setup/{project}.
func (s *Server) ChangeCodingSharedSetup(w http.ResponseWriter, r *http.Request, project string) {
	var body CodingSharedChange
	if !decodeJSONRequest(w, r, &body) {
		return
	}
	given := valueOf(body.Choices)
	choices, ok := sharedChoices(w, &given)
	if !ok {
		return
	}
	isSave := body.Action == CodingSharedChangeActionSave
	if !isSave && body.Action != CodingSharedChangeActionKeep || isSave && valueOf(body.Token) == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "action is keep, or save with the token of a plan.")
		return
	}
	s.withSharedSetup(w, r, project, func(db *coding.DB, setup *answers.SharedSetup) (any, error) {
		var result answers.SetupResult
		if isSave {
			result = setup.Save(r.Context(), db, choices, *body.Token)
		} else {
			result = setup.Keep(r.Context(), db)
		}
		return CodingSetupResult{Id: result.ID, Name: present(result.Name), Done: result.Problem == "", Problem: present(result.Problem), Change: present(result.Change)}, nil
	})
}

func (s *Server) withSharedSetup(w http.ResponseWriter, r *http.Request, project string, do func(*coding.DB, *answers.SharedSetup) (any, error)) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		scope, err := s.scopeOf(r, db, []string{project})
		if err != nil {
			return nil, err
		}
		setup, err := answers.SharedSetupOf(r.Context(), db, scope, project)
		if err != nil {
			return nil, err
		}
		return do(db, setup)
	})
}

func sharedChoices(w http.ResponseWriter, body *CodingSharedChoices) (choices *agentsetup.Choices, ok bool) {
	choices = &agentsetup.Choices{Places: map[string]agentsetup.Place{}, Picks: map[string]agentsetup.Pick{}}
	for id, place := range valueOf(body.Places) {
		switch place := agentsetup.Place(place); place {
		case agentsetup.PlaceAll, agentsetup.PlaceClaude, agentsetup.PlaceOthers:
			choices.Places[id] = place
		default:
			writeError(w, http.StatusBadRequest, "invalid_request", "A place is all, claude or others.")
			return nil, false
		}
	}
	for id, pick := range valueOf(body.Picks) {
		switch pick := agentsetup.Pick(pick); pick {
		case agentsetup.PickClaude, agentsetup.PickShared, agentsetup.PickBoth:
			choices.Picks[id] = pick
		default:
			writeError(w, http.StatusBadRequest, "invalid_request", "A pick is claude, shared or both.")
			return nil, false
		}
	}
	return choices, true
}

func codingSharedSetup(setup *answers.SharedSetup) CodingSharedSetup {
	rules := setup.Rules
	mapped := CodingSharedSetup{
		Repository: codingRepository(&setup.Project), State: CodingSharedSetupState(rules.State), Tool: present(rules.Tool),
		Trouble: present(CodingSharedSetupTrouble(rules.Trouble)), IsOpen: setup.IsOpen(), OthersName: rules.OthersName(),
		ClaudeFile: insideOf(setup.Project.Path, rules.ClaudeFile),
		Agents: mapAll(setup.Agents, func(use *coding.AgentUse) CodingSharedAgent {
			return CodingSharedAgent{Agent: CodingAgentId(use.Agent), Sessions: use.Sessions, LastUsedAt: use.LastAt}
		}),
	}
	mapped.All, mapped.OnlyClaude, mapped.OnlyOthers = rules.Counts()
	if setup.Saved != nil {
		mapped.Saved = &CodingSharedSaved{Change: setup.Saved.ID(), At: setup.Saved.At}
	}
	if setup.Kept != nil {
		mapped.Kept = present(setup.Kept.ID())
	}
	return mapped
}

func codingSharedRule(rule *agentsetup.SharedRule) CodingSharedRule {
	return CodingSharedRule{
		Id: rule.ID, Section: withoutSecrets(rule.Section), Text: ruleText(rule), InClaude: rule.InClaude, InShared: rule.InShared,
		Place: CodingRulePlace(rule.Place), Because: present(CodingSharedRuleBecause(rule.Because)), IsFixed: rule.IsFixed,
	}
}

// ruleText is a rule without a key or a password. One that is only a part of one, such as the lines below "Password:",
// has another text in its place.
func ruleText(rule *agentsetup.SharedRule) string {
	text := withoutSecrets(rule.Text)
	if rule.HasSecret && text == rule.Text {
		return agentsetup.SecretText
	}
	return text
}

// insideOf is a path from the folder of a project.
func insideOf(project, file string) string {
	if path, err := filepath.Rel(project, file); err == nil && filepath.IsLocal(path) {
		return filepath.ToSlash(path)
	}
	return ""
}

func withoutSecrets(text string) string { return agentsetup.WithoutSecrets(text) }
