package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/tools"
)

const skillTestTool = "coding_skill_test"

// startSkillTest goes with each command that starts runs.
const startSkillTest = "The user starts it in their own terminal. Never start it yourself: its runs use a part of the limit of their plan, or cost money with an API key."

type skillTestGuide struct {
	Guide string `json:"guide"`
}

func (*skillTestGuide) shorten() bool { return false }

type knownSkillTest struct {
	Name  string `json:"name"`
	Skill string `json:"skill"`
	State string `json:"state"`
	Why   string `json:"why,omitempty"`
	// Command starts the runs, or goes on with them.
	Command string            `json:"command,omitempty"`
	Fewest  int               `json:"fewest_runs,omitempty"`
	Usual   int               `json:"usual_runs,omitempty"`
	Most    int               `json:"most_runs,omitempty"`
	Done    int               `json:"runs_done,omitempty"`
	Results []skillTestResult `json:"results,omitempty"`
}

type skillTestResult struct {
	Model   string `json:"model"`
	Date    string `json:"date"`
	Verdict string `json:"verdict,omitempty"`
	// Advice is keep, drop or not_sure.
	Advice string `json:"advice,omitempty"`
	// Says has the answer first, then the reasons.
	Says []string `json:"says"`
	// LongTest is there after a small test when a long one can say more.
	LongTest string `json:"long_test,omitempty"`
	Older    string `json:"older,omitempty"`
}

type skillTestsAnswer struct {
	Project string           `json:"project"`
	Tests   []knownSkillTest `json:"tests"`
	rest
	Next  string `json:"next"`
	URL   string `json:"url"`
	total int
}

func (a *skillTestsAnswer) shorten() bool {
	if len(a.Tests) > 1 {
		dropped := drop(&a.Tests)
		a.page(len(a.Tests), a.total)
		return dropped
	}
	if len(a.Tests) == 0 {
		return false
	}
	test := &a.Tests[0] // The next page starts after it, so it stays.
	if len(test.Results) > 1 {
		return drop(&test.Results)
	}
	if len(test.Results) == 1 && len(test.Results[0].Says) > 1 {
		return drop(&test.Results[0].Says)
	}
	return cutLongest(&test.Why)
}

type savedSkillTest struct {
	Name    string `json:"name"`
	Works   bool   `json:"works"`
	Problem string `json:"problem,omitempty"`
	Command string `json:"command,omitempty"`
	Fewest  int    `json:"fewest_runs,omitempty"`
	Usual   int    `json:"usual_runs,omitempty"`
	Most    int    `json:"most_runs,omitempty"`
	// OnBothSides names what the side without the skill still has.
	OnBothSides string `json:"on_both_sides,omitempty"`
	Next        string `json:"next"`
}

func (a *savedSkillTest) shorten() bool { return cutLongest(&a.Problem, &a.OnBothSides) }

func skillTest(ctx context.Context, q *question, args json.RawMessage) (answer, error) {
	var in struct {
		Guide  bool
		Name   string
		Test   json.RawMessage
		Offset int
	}
	if err := decodeCoding(args, &in); err != nil {
		return nil, err
	}
	if err := notNegative(in.Offset); err != nil {
		return nil, err
	}
	hasTest := len(in.Test) > 0 && !bytes.Equal(in.Test, []byte("null"))
	switch {
	case hasTest && in.Name == "":
		return nil, fmt.Errorf("%w: a test needs a name", tools.ErrInvalidArguments)
	case hasTest:
		return saveSkillTest(ctx, q, in.Name, in.Test)
	case in.Guide:
		return &skillTestGuide{Guide: skillsuite.ToolGuide(skillTestTool)}, nil
	}
	return listSkillTests(q, in.Name, in.Offset)
}

func listSkillTests(q *question, name string, offset int) (answer, error) {
	known, err := skillsuite.List(q.data, q.places.ClaudeFolder)
	if err != nil {
		return nil, err
	}
	result := &skillTestsAnswer{
		Project: q.project.Name, Tests: []knownSkillTest{}, URL: q.agents + "/skills", rest: rest{offset: offset},
		Next: "Tell the user the advice and the first sentence of a result, then the numbers and how sure it is. Never make it stronger than it is. A command goes on with a test or does it: " + startSkillTest,
	}
	here := coding.ProjectFolder(q.folder)
	for i := range known {
		test := &known[i]
		if test.Project == "" || coding.ProjectFolder(test.Project) != here || name != "" && name != test.Name && name != test.SkillName {
			continue
		}
		result.Tests = append(result.Tests, mapSkillTest(test))
	}
	result.total = len(result.Tests)
	result.Tests = result.Tests[min(offset, result.total):]
	if result.total == 0 {
		result.Next = "There is no test like this in the project yet. coding_skills says which skills are worth one. When the user wants a test, call this tool with guide."
	}
	return result, nil
}

func mapSkillTest(test *skillsuite.Known) knownSkillTest {
	mapped := knownSkillTest{Name: test.Name, Skill: test.SkillName, State: string(test.State), Why: test.Why, Done: test.Done}
	if test.State != skillsuite.Invalid && test.State != skillsuite.Finished {
		mapped.Command = test.Command()
		runs := test.Runs()
		mapped.Fewest, mapped.Usual, mapped.Most = runs.Fewest, runs.Usual, runs.Most
	}
	for i := range test.Results {
		is := &test.Results[i]
		result := skillTestResult{Model: is.Model, Date: date(is.FinishedAt)}
		if v := is.Verdict; v != nil {
			result.Verdict, result.Advice = string(v.Word), string(v.Advice())
			result.Says = append(result.Says, v.Says()...)
			if warning := is.Warning(); warning != "" {
				result.Says = append(result.Says, warning)
			}
			result.Says = append(result.Says, v.Limits()...)
			result.LongTest = test.LongTest(&is.Report)
			if cost := v.CostText(); cost != "" {
				result.Says = append(result.Says, cost)
			}
		}
		if is.Opening != nil {
			result.Says = append(result.Says, is.Opening.Says()...)
		}
		result.Says = append(result.Says, is.Notes()...)
		switch {
		case is.SkillChanged && test.Skill == nil:
			result.Older = "This result can be out of date."
		case is.SkillChanged:
			result.Older = "The skill was changed after this result, so it can be wrong now."
		case is.TestChanged:
			result.Older = "The test was changed after this result."
		}
		mapped.Results = append(mapped.Results, result)
	}
	return mapped
}

// saveSkillTest saves a test of this project that an agent wrote, and tries its checks. It starts no agent.
func saveSkillTest(ctx context.Context, q *question, name string, test json.RawMessage) (answer, error) {
	folder := coding.ProjectFolder(q.folder)
	test, err := withProject(test, folder)
	if err != nil {
		return nil, err
	}
	suite, err := skillsuite.Parse(test)
	if err != nil {
		return nil, err
	}
	if coding.ProjectFolder(suite.Project) != folder {
		return nil, fmt.Errorf("%w: project must be the one that you work in. Leave it out", tools.ErrInvalidArguments)
	}
	if err := skillsuite.Save(q.data, name, suite); err != nil {
		return nil, err
	}
	runs := suite.Runs(false)
	result := &savedSkillTest{Name: name, Fewest: runs.Fewest, Usual: runs.Usual, Most: runs.Most}
	t, err := skillsuite.Open(q.data, name)
	if err == nil {
		err = t.Check(ctx)
	}
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		result.Problem = err.Error()
		result.Next = "The test is saved, but it can't start like this. Repair what problem says and call the tool again with the same name. If it is about the setup of the user, tell them."
		return result, nil
	}
	result.OnBothSides = skillsuite.Plain(t.OnBothSides())
	result.Works, result.Command = true, (&skillsuite.Known{Name: name}).Command()
	result.Next = "The checks work. If on_both_sides names something that has the rules of the skill too, change the tasks that need only those. Then tell the user in two sentences what the tasks are and how many runs it takes, and give them the command. " + startSkillTest
	return result, nil
}

// withProject fills in the project of a test that has none.
func withProject(test json.RawMessage, folder string) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(test, &fields); err != nil {
		return nil, fmt.Errorf("%w: test must be an object", tools.ErrInvalidArguments)
	}
	if _, has := fields["project"]; has {
		return test, nil
	}
	if folder == "" || !filepath.IsAbs(folder) {
		return nil, errors.New("this folder is in no project, so its skills can't be tested")
	}
	project, err := json.Marshal(folder)
	if err != nil {
		return nil, err
	}
	fields["project"] = project
	return json.Marshal(fields)
}
