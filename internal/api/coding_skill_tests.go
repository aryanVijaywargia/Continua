package api

import (
	"net/http"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/skillsuite"
)

// ListCodingSkillTests handles GET /api/coding/skill-tests.
func (s *Server) ListCodingSkillTests(w http.ResponseWriter, r *http.Request) {
	s.readCoding(w, func(*coding.DB) (any, error) {
		tests, err := skillsuite.List(s.coding.Folder(), s.coding.Places().ClaudeFolder)
		if err != nil {
			return nil, err
		}
		return CodingSkillTestList{Tests: mapAll(tests, codingSkillTest)}, nil
	})
}

func codingSkillTest(test *skillsuite.Known) CodingSkillTest {
	mapped := CodingSkillTest{
		Name: test.Name, State: CodingSkillTestState(test.State), Why: present(homePaths(test.Why)), Command: test.Command(),
		Skill: present(test.SkillName), Project: present(homePaths(test.Project)),
		RunsDone: present(test.Done), Results: make([]CodingSkillTestResult, len(test.Results)),
	}
	for i := range test.Results {
		mapped.Results[i] = codingSkillTestResult(&test.Results[i])
		mapped.Results[i].Again = test.Again(&test.Results[i])
	}
	if test.Skill != nil {
		inProject := !test.Skill.IsPersonal
		mapped.SkillInProject = &inProject
	}
	if s := test.Suite; s != nil {
		tasks := len(s.Tasks)
		fewest, most := s.Runs()
		mapped.Promise, mapped.Tasks, mapped.FewestRuns, mapped.MostRuns = present(s.Promise), &tasks, &fewest, &most
	}
	return mapped
}

func codingSkillTestResult(result *skillsuite.Result) CodingSkillTestResult {
	mapped := CodingSkillTestResult{
		Model: result.Model, FinishedAt: result.FinishedAt, SkillChanged: result.SkillChanged, TestChanged: result.TestChanged,
		Runs: result.Runs, Broken: result.Broken, Refused: result.Refused, Notes: result.Notes(),
	}
	if v := result.Verdict; v != nil {
		mapped.Verdict = &CodingSkillVerdict{
			Word: CodingSkillVerdictWord(v.Word), Says: v.Says(), CostSays: present(v.CostText()),
			PassedWithout: v.PassedWithout, PassedWith: v.PassedWith, Low: v.Low, High: v.High,
			Tasks: mapAll(v.Tasks, func(task *skillsuite.TaskCount) CodingSkillTaskCount {
				return CodingSkillTaskCount{Name: task.Name, Runs: task.Runs, PassedWithout: task.Without, PassedWith: task.With, Opened: task.Opened}
			}),
		}
	}
	if o := result.Opening; o != nil {
		mapped.Opening = &CodingSkillOpening{Says: o.Says(), Requests: mapAll(o.Lines(), func(line *skillsuite.OpeningLine) CodingSkillRequestCount {
			return CodingSkillRequestCount{About: line.About, Runs: line.Runs, Opened: line.Opened}
		})}
	}
	return mapped
}
