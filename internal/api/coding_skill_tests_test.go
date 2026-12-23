package api

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding/skillsuite"
	"github.com/continua-ai/continua/internal/coding/verdict"
)

func TestCodingSkillTests(t *testing.T) {
	const target = "/api/coding/skill-tests"
	router, section := newCodingRouter(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	section.SetPlaces(&agentsetup.Places{ClaudeFolder: filepath.Join(home, ".claude")})
	storeCodingSession(t, section, "s1")
	assert.Equal(t, CodingSkillTestList{Tests: []CodingSkillTest{}}, getCoding[CodingSkillTestList](t, router, target))

	put := func(name string, value any) {
		text, isText := value.(string)
		if !isText {
			data, err := json.Marshal(value)
			require.NoError(t, err)
			text = string(data)
		}
		require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o700))
		require.NoError(t, os.WriteFile(name, []byte(text), 0o600))
	}
	put(filepath.Join(home, ".claude", "skills", "tides", "SKILL.md"), "---\nname: tides\n---\nText\n")
	require.NoError(t, os.Mkdir(filepath.Join(home, "shop"), 0o700))
	requests := []skillsuite.Request{}
	for kind, n := range map[verdict.RequestKind]int{verdict.Named: 6, verdict.Unnamed: 6, verdict.Near: 8} {
		for i := range n {
			requests = append(requests, skillsuite.Request{Kind: kind, Ask: string(kind) + " request " + string(rune('a'+i))})
		}
	}
	folder := filepath.Join(section.Folder(), skillsuite.FolderName, "sea")
	put(filepath.Join(folder, skillsuite.FileName), skillsuite.Suite{Skill: "tides", Project: filepath.Join(home, "shop"), Promise: "It knows the tides.", Requests: requests})
	put(filepath.Join(folder, "0123abcd", "made-by-continua"), "")
	put(filepath.Join(folder, "0123abcd", "result.json"), skillsuite.Report{
		Skill: "tides", Model: "claude-opus-5-6", FinishedAt: time.Now(), Runs: 40, Broken: 1, Refused: 29, Versions: []string{"2.1.357"},
		Verdict: &skillsuite.Verdict{Word: verdict.Helps, First: verdict.Helps, PassedWith: 1, Low: 0.5, High: 1, Tasks: []skillsuite.TaskCount{{Name: "a", Runs: 2, With: 2, Opened: 2}}},
		Opening: &skillsuite.Opening{Opening: &verdict.Opening{Reach: verdict.Opens, Named: verdict.Count{Runs: 6, Opened: 6}}},
	})
	put(filepath.Join(section.Folder(), skillsuite.FolderName, "broken", skillsuite.FileName), "{")

	list := getCoding[CodingSkillTestList](t, router, target).Tests
	require.Len(t, list, 2)
	assert.Equal(t, []any{"broken", CodingSkillTestStateInvalid}, []any{list[0].Name, list[0].State})
	assert.NotNil(t, list[0].Why)
	sea := list[1]
	assert.Equal(t, []any{"sea", CodingSkillTestStateChanged, "continua skills test sea", "tides", "~/shop"}, []any{sea.Name, sea.State, sea.Command, *sea.Skill, *sea.Project})
	require.Len(t, sea.Results, 1)
	result := sea.Results[0]
	assert.Equal(t, "continua skills test sea --model claude-opus-5-6 --thorough --again", result.Again)
	require.NotNil(t, sea.SkillInProject)
	assert.False(t, *sea.SkillInProject)
	assert.Equal(t, []int{40, 1, 29}, []int{result.Runs, result.Broken, result.Refused})
	assert.Equal(t, CodingSkillVerdictWord("helps"), result.Verdict.Word)
	assert.Equal(t, "The skill helps with these tasks.", result.Verdict.Says[0])
	assert.Equal(t, []CodingSkillTaskCount{{Name: "a", RunsWithout: 2, RunsWith: 2, PassedWith: 2, Opened: 2}}, result.Verdict.Tasks)
	assert.Equal(t, []any{CodingSkillVerdictAdvice("keep"), 0.5, []string{}}, []any{result.Verdict.Advice, *result.Verdict.Low, result.Verdict.Limits})
	assert.Nil(t, result.LongTest)
	assert.Nil(t, result.Verdict.CostSays)
	assert.Equal(t, []CodingSkillRequestCount{{About: "needs it, with its words", Runs: 6, Opened: 6}}, result.Opening.Requests)
	assert.Contains(t, result.Notes[0], "40 runs")

	// A small test has no size, and says how to go on with the long one.
	put(filepath.Join(folder, "0123abcd", "result.json"), skillsuite.Report{
		Skill: "tides", Model: "claude-opus-5-6", FinishedAt: time.Now(), Runs: 11,
		Verdict: &skillsuite.Verdict{Word: verdict.NotNeeded, Small: &verdict.SmallCount{Right: 5}, Tasks: make([]skillsuite.TaskCount, 8)},
	})
	result = getCoding[CodingSkillTestList](t, router, target).Tests[1].Results[0]
	assert.Equal(t, "continua skills test sea --model claude-opus-5-6 --thorough", *result.LongTest)
	assert.Equal(t, &CodingSkillSmallCount{Right: 5}, result.Verdict.Small)
	assert.Nil(t, result.Warning)
	assert.Equal(t, CodingSkillVerdictAdvice("drop"), result.Verdict.Advice)
	assert.Len(t, result.Verdict.Limits, 3)
	assert.Nil(t, result.Verdict.PassedWith)

	// One skill has a test, and the other one has none.
	put(filepath.Join(home, ".claude", "skills", "moon", "SKILL.md"), "---\nname: moon\n---\nText\n")
	tests := map[string][]string{}
	for _, skill := range getCoding[CodingSkillList](t, router, "/api/coding/skills").Skills {
		tests[skill.Name] = skill.Tests
	}
	assert.Equal(t, []string{"sea"}, tests["tides"])
	assert.Equal(t, []string{}, tests["moon"])
}

// TestCodingSkillTest_Ask shows what a task asks only for the test that the result is from.
func TestCodingSkillTest_Ask(t *testing.T) {
	no, yes := false, true
	report := skillsuite.Report{Refused: 2, LockMatters: &no, Verdict: &skillsuite.Verdict{Word: verdict.Helps, Tasks: []skillsuite.TaskCount{{Name: "a"}, {Name: "gone"}}}}
	doubted := report
	doubted.LockMatters = &yes
	mapped := codingSkillTest(&skillsuite.Known{
		Suite:   &skillsuite.Suite{Tasks: []skillsuite.Task{{Name: "a", Ask: "Write a note."}}},
		Results: []skillsuite.Result{{Report: report}, {Report: doubted, TestChanged: true}, {}},
	})
	tasks := mapped.Results[0].Verdict.Tasks
	require.NotNil(t, tasks[0].Ask)
	assert.Equal(t, "Write a note.", *tasks[0].Ask)
	assert.Nil(t, tasks[1].Ask)
	assert.Nil(t, mapped.Results[0].Warning)
	assert.Nil(t, mapped.Results[1].Verdict.Tasks[0].Ask, "the task can have asked for something else")
	require.NotNil(t, mapped.Results[1].Warning)
	assert.Contains(t, *mapped.Results[1].Warning, "the lock had refused")
}
