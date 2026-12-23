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
			OtherTests: slices.Concat([]string{}, list.OtherTests),
		}, nil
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
			return CodingMissedRequest{SessionId: m.SessionID, At: m.At, Prompt: m.Prompt, Words: slices.Concat([]string{}, m.Words)}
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
	return CodingSkillAdvice{
		Name: skill.Name, Group: CodingSkillAdviceGroup(skill.Group), CleanUp: skill.CleanUp, Files: slices.Concat([]string{}, skill.Files),
		Tests: slices.Concat([]string{}, skill.Tests), CanTest: skill.CanTest,
		Facts: mapAll(skill.Facts, codingSkillFact), Seen: mapAll(skill.Seen, codingSkillSeen),
	}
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
		Models: mapAll(seen.Models, func(on *coding.SkillOnModel) CodingSkillOnModel {
			return CodingSkillOnModel{Model: on.Model, Sessions: on.Sessions, OpenedSessions: on.Opened}
		}),
	}
}
