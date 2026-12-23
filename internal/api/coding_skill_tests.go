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
		mapped.Results[i].LongTest = present(test.LongTest(&test.Results[i].Report))
	}
	if test.Skill != nil {
		inProject := !test.Skill.IsPersonal
		mapped.SkillInProject = &inProject
	}
	if s := test.Suite; s != nil {
		asks := make(map[string]string, len(s.Tasks))
		for i := range s.Tasks {
			asks[s.Tasks[i].Name] = s.Tasks[i].Ask
		}
		for i := range mapped.Results {
			result := &mapped.Results[i]
			if result.Verdict == nil || result.TestChanged { // A task of this name can have asked for something else.
				continue
			}
			for j := range result.Verdict.Tasks {
				result.Verdict.Tasks[j].Ask = present(asks[result.Verdict.Tasks[j].Name])
			}
		}
		tasks := len(s.Tasks)
		runs := test.Runs()
		mapped.Promise, mapped.Tasks = present(s.Promise), &tasks
		mapped.FewestRuns, mapped.UsualRuns, mapped.MostRuns = &runs.Fewest, present(runs.Usual), &runs.Most
	}
	return mapped
}

func codingSkillTestResult(result *skillsuite.Result) CodingSkillTestResult {
	mapped := CodingSkillTestResult{
		Model: result.Model, FinishedAt: result.FinishedAt, SkillChanged: result.SkillChanged, TestChanged: result.TestChanged,
		Runs: result.Runs, Broken: result.Broken, Refused: result.Refused, Notes: result.Notes(),
		Warning: present(result.Warning()),
	}
	if v := result.Verdict; v != nil {
		mapped.Verdict = &CodingSkillVerdict{
			Word: CodingSkillVerdictWord(v.Word), Advice: CodingSkillVerdictAdvice(v.Advice()), Says: v.Says(), Limits: append([]string{}, v.Limits()...),
			CostSays: present(v.CostText()), PassedWithout: v.PassedWithout,
			Tasks: mapAll(v.Tasks, func(task *skillsuite.TaskCount) CodingSkillTaskCount {
				return CodingSkillTaskCount{Name: task.Name, RunsWithout: task.RunsWithout, RunsWith: task.Runs, PassedWithout: task.Without, PassedWith: task.With, Opened: task.Opened}
			}),
		}
		if c := v.Small; c != nil {
			mapped.Verdict.Small = &CodingSkillSmallCount{Right: c.Right, Rescued: c.Rescued, Held: c.Held, Unopened: c.Unopened, Broke: c.Broke}
		} else {
			mapped.Verdict.PassedWith, mapped.Verdict.Low, mapped.Verdict.High = &v.PassedWith, &v.Low, &v.High
		}
	}
	if o := result.Opening; o != nil {
		mapped.Opening = &CodingSkillOpening{Says: o.Says(), Requests: mapAll(o.Lines(), func(line *skillsuite.OpeningLine) CodingSkillRequestCount {
			return CodingSkillRequestCount{About: line.About, Runs: line.Runs, Opened: line.Opened}
		})}
	}
	return mapped
}
