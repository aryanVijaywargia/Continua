package api

import (
	"net/http"
	"slices"
	"time"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/answers"
)

// maxMissed is how many requests an answer has. More of them would not be read.
const maxMissed = 5

// ListCodingSkills handles GET /api/coding/skills.
func (s *Server) ListCodingSkills(w http.ResponseWriter, r *http.Request, params ListCodingSkillsParams) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		filter := codingFilter(params.Project, params.Agent, params.Machine, nil, nil)
		scope, err := s.scopeOf(r, db, filter.Projects)
		if err != nil {
			return nil, err
		}
		list, err := answers.Skills(r.Context(), db, scope, &filter, time.Now())
		if err != nil {
			return nil, err
		}
		return CodingSkillList{
			Reading: scope.Reading, BuiltIn: len(list.BuiltIn), Notes: mapAll(list.Notes, codingSkillFact), Skills: mapAll(list.Skills, codingSkillAdvice),
			OtherTests: append([]string{}, list.OtherTests...),
		}, nil
	})
}

// ListCodingSkillUses handles GET /api/coding/skill-uses.
func (s *Server) ListCodingSkillUses(w http.ResponseWriter, r *http.Request, params ListCodingSkillUsesParams) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		filter := codingFilter(params.Project, params.Agent, params.Machine, params.From, params.To)
		skills, sessions, err := db.SkillUses(r.Context(), &filter)
		if err != nil {
			return nil, err
		}
		return CodingSkillUseList{SessionCount: sessions, Skills: mapAll(skills, codingSkillUse)}, nil
	})
}

// ListCodingMissedSkill handles GET /api/coding/skills/{name}/missed.
func (s *Server) ListCodingMissedSkill(w http.ResponseWriter, r *http.Request, name string, params ListCodingMissedSkillParams) {
	s.readCoding(w, func(db *coding.DB) (any, error) {
		filter := codingFilter(params.Project, params.Agent, params.Machine, nil, nil)
		scope, err := s.scopeOf(r, db, filter.Projects)
		if err != nil {
			return nil, err
		}
		missed, looked, err := answers.MissedOpenings(r.Context(), db, scope, name, &filter, maxMissed, time.Now())
		if err != nil {
			return nil, err
		}
		return CodingMissedList{Looked: looked, Requests: mapAll(missed, func(m *coding.Missed) CodingMissedRequest {
			return CodingMissedRequest{SessionId: m.SessionID, At: m.At, Prompt: m.Prompt, Words: append([]string{}, m.Words...)}
		})}, nil
	})
}

// scopeOf is setupScope with these projects, or with all of them.
func (s *Server) scopeOf(r *http.Request, db *coding.DB, wanted []string) (scope *answers.SetupScope, err error) {
	scope = s.setupScope()
	if scope.Projects, err = db.SetupProjects(r.Context()); err != nil {
		return nil, err
	}
	if len(wanted) > 0 {
		scope.Projects = slices.DeleteFunc(scope.Projects, func(p coding.Repository) bool { return !slices.Contains(wanted, p.ID) })
	}
	return scope, nil
}

func codingSkillAdvice(skill *answers.SkillAdvice) CodingSkillAdvice {
	mapped := CodingSkillAdvice{
		Name: skill.Name, Group: CodingSkillAdviceGroup(skill.Group), CleanUp: skill.CleanUp, Files: append([]string{}, skill.Files...),
		Tests: append([]string{}, skill.Tests...), CanTest: skill.CanTest,
		Facts: mapAll(skill.Facts, codingSkillFact), Seen: mapAll(skill.Seen, codingSkillSeen),
		Origin: codingSkillOrigin(skill.Origin), HiddenUse: present(skill.HiddenUse), StartTokens: present(skill.StartTokens),
	}
	if len(skill.OffFiles) > 0 {
		files := mapAll(skill.OffFiles, func(file *string) string { return homePath(*file) })
		mapped.OffFiles = &files
	}
	return mapped
}

func codingSkillOrigin(origin *answers.SkillOrigin) *CodingSkillOrigin {
	switch {
	case origin == nil:
		return nil
	case origin.Plugin != "":
		return &CodingSkillOrigin{Kind: CodingSkillOriginKindPlugin, Plugin: &origin.Plugin}
	case len(origin.Projects) == 0:
		return &CodingSkillOrigin{Kind: CodingSkillOriginKindUser}
	}
	mapped := &CodingSkillOrigin{Kind: CodingSkillOriginKindProject}
	if len(origin.Projects) == 1 {
		repository := codingRepository(&origin.Projects[0])
		mapped.Repository = &repository
	}
	return mapped
}

func codingSkillFact(fact *answers.SkillFact) CodingSkillFact {
	mapped := CodingSkillFact{Kind: CodingSkillFactKind(fact.Kind), Agent: CodingAgentId(fact.Agent), Says: homePaths(fact.Says), Do: present(homePaths(fact.Do))}
	if len(fact.Proof) > 0 {
		proof := mapAll(fact.Proof, codingProof)
		mapped.Proof = &proof
	}
	return mapped
}

func codingSkillSeen(seen *coding.SkillSeen) CodingSkillSeen {
	return CodingSkillSeen{
		Agent: CodingAgentId(seen.Agent), Sessions: seen.Listed, OpenedSessions: seen.Opened, ByUser: seen.ByUser, ByAgent: seen.ByAgent,
		FirstListedAt: seen.FirstListed, LastOpenedAt: present(seen.LastOpened),
		Models: mapAll(seen.Models, codingSkillOnModel),
	}
}

func codingSkillUse(use *coding.SkillUse) CodingSkillUse {
	return CodingSkillUse{
		Agent: CodingAgentId(use.Agent), Name: use.Name, Sessions: use.Listed, OpenedSessions: use.Opened, ByUser: use.ByUser, ByAgent: use.ByAgent,
		Models: mapAll(use.Models, codingSkillOnModel),
		UsedIn: mapAll(use.Projects, func(in *coding.SkillInProject) CodingSkillInProject {
			return CodingSkillInProject{Repository: codingRepository(&in.Repository), OpenedSessions: in.Opened}
		}),
		UsesOverTime: mapAll(use.OverTime, func(uses *coding.UsesAt) CodingUsesAt { return CodingUsesAt{At: uses.At, Uses: int(uses.Uses)} }),
	}
}

func codingSkillOnModel(on *coding.SkillOnModel) CodingSkillOnModel {
	return CodingSkillOnModel{Model: on.Model, Sessions: on.Sessions, OpenedSessions: on.Opened}
}
