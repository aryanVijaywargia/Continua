package coding

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

const noRule = "make: *** No rule to make target 'preview'.  Stop."

// applied says that the user took a suggestion on that day, and returns what came of it.
func applied(t *testing.T, db *DB, id string, daysAgo int, skill string) *Change {
	t.Helper()
	require.NoError(t, db.Decide(context.Background(), []string{id}, &Decision{State: DecisionApplied, Skill: skill}))
	decidedAt(t, db, time.Now().AddDate(0, 0, -daysAgo))
	for _, c := range changesOf(t, db, &Filter{}) {
		if c.Kind == ChangeSuggestion {
			require.Len(t, c.Answered, 1)
			return c
		}
	}
	require.Fail(t, "the suggestion is no change")
	return nil
}

// expire deletes the text of before the last 90 days.
func expire(t *testing.T, db *DB) {
	t.Helper()
	require.NoError(t, db.ExpireText(context.Background()))
	db.found.drop()
}

// A problem that needs text to be seen did not come up when the text went away.
func TestChanges_TextIsGone(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(125, 120, func(i int, h *history) {
		h.answer(1).sh("make preview", noRule, map[bool]agentlog.Mark{true: agentlog.Failed, false: agentlog.OK}[i%2 == 0])
	})...)
	expire(t, db)
	c := applied(t, db, habitsOf(t, db, HabitFailing)[0].ID, 65, "")
	a := c.Answered[0]
	assert.Equal(t, 60, c.Before)
	assert.InDelta(t, 25, a.SessionsBefore, 1, "the others have no text")
	assert.InDelta(t, 0.5, a.Before, 0.03)
	assert.InDelta(t, 0.5, a.After, 0.03)
	assert.NotContains(t, []Trend{TrendLower, TrendHigher}, a.Trend)
}

// An agent that looks for the failures knows of them, but only the text of the command shows it.
func TestChanges_TextOfChecksIsGone(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(125, 120, func(i int, h *history) {
		command := `go test ./cart 2>&1 | grep -E -- "--- FAIL|^ok"`
		if i%5 == 0 {
			command = "go test ./cart 2>&1 | tail -5"
		}
		h.answer(1).sh(command, failOutput, agentlog.OK)
	})...)
	expire(t, db)
	a := applied(t, db, findingsOf(t, db, FindingUnmarked)[0].ID, 65, "").Answered[0]
	assert.InDelta(t, 25, a.SessionsBefore, 1)
	assert.InDelta(t, 0.2, a.Before, 0.05)
	assert.InDelta(t, 0.2, a.After, 0.05)
}

// The sessions that still have their text are enough for an answer.
func TestChanges_ProblemsOfSomeWithText(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(105, 100, func(i int, h *history) {
		if h.answerOf(map[bool]string{true: "a", false: "b"}[i < 55], agentlog.Tokens{Output: 1}); i%2 == 0 && i < 55 {
			h.fails("make x").fails("make x").fails("make x")
		}
	})...)
	c := changesOf(t, db, &Filter{})[0]
	assert.True(t, c.AllProblems)
	assert.InDelta(t, 40, c.Problems.SessionsBefore, 1)
	assert.Equal(t, 55, c.Before)
	assert.Equal(t, TrendLower, c.Problems.Trend)
}

// That a command failed again and again is only known when Continua read its text.
func TestChanges_ProblemsWithoutText(t *testing.T) {
	histories := func() []*history {
		return daily(150, 110, func(i int, h *history) {
			h.answerOf(map[bool]string{true: "a", false: "b"}[i < 55], agentlog.Tokens{Output: 1})
			if i%2 == 0 {
				h.fails("make x").fails("make x").fails("make x")
			}
		})
	}
	db := openTestDB(t)
	storeAll(t, db, histories()...)
	c := changesOf(t, db, &Filter{})[0]
	assert.False(t, c.AllProblems)
	assert.Equal(t, TrendUnknown, c.Problems.Trend, "what can be seen is the same, and the rest nobody knows")

	db = openTestDB(t)
	forEver := 0
	require.NoError(t, db.ChangeSettings(context.Background(), SettingsChange{KeepTextDays: &forEver}))
	storeAll(t, db, histories()...)
	c = changesOf(t, db, &Filter{})[0]
	assert.True(t, c.AllProblems)
	assert.InDelta(t, 0.5, c.Problems.Before, 0.02)
	assert.Equal(t, TrendSame, c.Problems.Trend)
}

// Both sides count the row that came back, and not the longer one that was seen a few times.
func TestChanges_RepeatedCommands(t *testing.T) {
	for goesOn, want := range map[bool]Trend{true: TrendUnknown, false: TrendLower} {
		db := openTestDB(t)
		histories := daily(65, 60, func(i int, h *history) {
			h.answer(1)
			if i%2 == 0 && (i < 30 || goesOn) {
				h.runs("make build", false).runs("make sign", false).runs("make upload", false)
			}
			if i%8 == 0 && i < 30 {
				h.runs("make announce", false)
			}
		})
		storeAll(t, db, histories...)
		a := applied(t, db, findingsOf(t, db, FindingRepeated)[0].ID, 35, "").Answered[0]
		assert.Len(t, a.Finding.Repeated.Commands, 4)
		assert.Equal(t, []string{"make build", "make sign", "make upload"}, a.Finding.Repeated.Row)
		assert.InDelta(t, 0.5, a.Before, 0.03)
		assert.Equal(t, a.Finding.Since.Again, a.Again)
		assert.Equal(t, want, a.Trend)
	}
}

// A run that shows no result can be one more failure that nobody saw.
func TestChanges_ChecksWithoutResult(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(65, 60, func(i int, h *history) {
		switch h.answer(1); {
		case i >= 30:
			h.sh("go test ./cart > out.txt 2>&1; echo finished", "finished", agentlog.OK)
		case i%3 == 0:
			h.sh("go test ./cart | tail -5", failOutput, agentlog.OK)
		default:
			h.sh("go test ./cart | tail -5", passOutput, agentlog.OK)
		}
	})...)
	a := applied(t, db, findingsOf(t, db, FindingUnmarked)[0].ID, 35, "").Answered[0]
	assert.InDelta(t, 1.0/3, a.Before, 0.03)
	assert.LessOrEqual(t, a.SessionsAfter, 1)
	assert.Equal(t, TrendUnknown, a.Trend)
}

// Many checks print nothing when they pass.
func TestChanges_QuietChecks(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(65, 60, func(i int, h *history) {
		output := ""
		if i%3 == 0 && i < 30 {
			output = "src/cart.ts(3,7): error TS2322: Type 'string' is not assignable to type 'number'."
		}
		h.answer(1).sh("npx tsc --noEmit 2>&1 | tail -20", output, agentlog.OK)
	})...)
	a := applied(t, db, findingsOf(t, db, FindingUnmarked)[0].ID, 35, "").Answered[0]
	assert.InDelta(t, 30, a.SessionsBefore, 1)
	assert.InDelta(t, 1.0/3, a.Before, 0.03)
	assert.Equal(t, TrendLower, a.Trend)
}

// What always failed beside it takes nothing from the gain, and neither do tests that find a fault.
func TestChanges_OtherFailuresAsBefore(t *testing.T) {
	db := openTestDB(t)
	histories := daily(65, 60, func(i int, h *history) {
		if h.answer(1).sh("make preview", "", agentlog.OK); i%2 == 0 && i < 30 {
			h.sh("make preview", noRule, agentlog.Failed)
		}
		if i%5 < 3 {
			h.sh("make preview", "cat: site.json: No such file or directory", agentlog.Failed)
		}
	})
	storeAll(t, db, histories[:30]...)
	var id string
	for _, habit := range habitsOf(t, db, HabitFailing) {
		if habit.Class == shell.NotFound {
			id = habit.ID
		}
	}
	storeAll(t, db, histories...)
	a := applied(t, db, id, 35, "").Answered[0]
	assert.Equal(t, TrendLower, a.Trend)
	assert.False(t, a.StillFails)

	db = openTestDB(t)
	histories = daily(65, 60, func(i int, h *history) {
		if h.answer(1); i < 30 && i%2 == 0 {
			h.sh("pnpm run test:web", `npm error Missing script: "test:web"`, agentlog.Failed).sh("npx vitest run", "Tests  4 passed (4)", agentlog.OK)
		}
		if i >= 30 {
			h.sh("npx vitest run", "Tests  1 failed | 3 passed (4)", agentlog.Failed)
		}
	})
	storeAll(t, db, histories[:30]...)
	id = findingsOf(t, db, FindingWorkedInstead)[0].ID
	storeAll(t, db, histories...)
	a = applied(t, db, id, 35, "").Answered[0]
	assert.Equal(t, TrendLower, a.Trend)
	assert.False(t, a.StillFails)
}

// The user runs the other command now, and that one fails.
func TestChanges_TheOtherCommandFails(t *testing.T) {
	db := openTestDB(t)
	const missing, worked = `npm error Missing script: "test:web"`, "pnpm --filter web check"
	histories := daily(65, 60, func(i int, h *history) {
		switch h.answer(1); {
		case i >= 30:
			h.sh(worked, "sh: 1: vitest: not found", agentlog.Failed)
		case i%2 == 0:
			h.sh("pnpm run test:web", missing, agentlog.Failed).sh(worked, "", agentlog.OK)
		}
	})
	storeAll(t, db, histories[:30]...)
	id := findingsOf(t, db, FindingWorkedInstead)[0].ID
	storeAll(t, db, histories...)
	a := applied(t, db, id, 35, "").Answered[0]
	assert.Equal(t, TrendLower, a.Trend)
	assert.True(t, a.StillFails)
}

// What an agent does with the skill that the user made is no work by hand.
func TestChanges_RepeatedWithSkill(t *testing.T) {
	for _, name := range []string{"release", ""} {
		db := openTestDB(t)
		storeAll(t, db, daily(65, 60, func(i int, h *history) {
			h.answer(1)
			if i > 30 && i%3 > 0 {
				h.step(agentlog.Tool, "Skill", time.Second, func(step *agentlog.Step) { step.Skill = "release" })
			}
			if i%3 == 0 && i < 30 || i > 30 && i%3 > 0 {
				h.runs("make build", false).runs("make sign", false).runs("make upload", false)
			}
		})...)
		a := applied(t, db, findingsOf(t, db, FindingRepeated)[0].ID, 35, name).Answered[0]
		assert.InDelta(t, 1.0/3, a.Before, 0.03)
		assert.Zero(t, a.Again)
		if name != "" {
			assert.Equal(t, TrendLower, a.Trend)
		} else {
			assert.InDelta(t, 10, a.SessionsAfter, 1, "nobody knows if the others did it with the new skill")
		}
	}
}

// The agent still does all of it by hand, only not as the row that a suggestion may name.
func TestChanges_StillByHand(t *testing.T) {
	release := []string{"make build", "make sign", "make upload"}
	row := func(h *history, commands ...string) {
		for _, command := range commands {
			h.runs(command, false)
		}
	}
	skill := func(h *history, mark agentlog.Mark) {
		h.step(agentlog.Tool, "Skill", time.Second, func(step *agentlog.Step) { step.Skill, step.Mark = "release", mark })
	}
	between := func(mark agentlog.Mark) func(h *history) {
		return func(h *history) {
			row(h, "make build")
			h.sh("git push", "", mark)
			row(h, "make sign", "make upload")
		}
	}
	asBefore := func(h *history) { row(h, release...) }
	long := []string{
		"docker build --tag registry.example.com/shop --file deploy/Dockerfile --build-arg CHANNEL=stable .",
		"docker push registry.example.com/shop --all-tags --disable-content-trust",
		"kubectl rollout restart deployment/shop --namespace production --context cluster-main",
	}
	use := func(name string, mark agentlog.Mark) func(h *history) {
		return func(h *history) {
			h.step(agentlog.Tool, "Skill", time.Second, func(step *agentlog.Step) { step.Skill, step.Mark = name, mark })
			row(h, release...)
		}
	}
	type sides struct {
		before, after func(h *history)
		want          Trend
		unnamed       bool
	}
	cases := map[string]sides{
		"after a refusal": {asBefore, func(h *history) {
			h.sh("terraform apply", "", agentlog.Denied)
			row(h, release...)
		}, TrendUnknown, false},
		"the skill is refused": {asBefore, func(h *history) {
			skill(h, agentlog.Denied)
			row(h, release...)
		}, TrendUnknown, false},
		"the skill does not load": {asBefore, func(h *history) {
			skill(h, agentlog.Failed)
			row(h, release...)
		}, TrendUnknown, false},
		"the last command fails": {asBefore, func(h *history) {
			row(h, "make build", "make sign")
			h.sh("make upload", "make: *** [Makefile:9: upload] Error 1", agentlog.Failed)
		}, TrendUnknown, false},
		"in one line": {asBefore, func(h *history) {
			row(h, "make build && make sign && make upload")
		}, TrendUnknown, false},
		"with another command that is allowed now": {func(h *history) {
			asBefore(h)
			between(agentlog.Denied)(h)
		}, between(agentlog.OK), TrendUnknown, false},
		"with the skill": {asBefore, func(h *history) {
			skill(h, agentlog.OK)
			row(h, release...)
		}, TrendLower, false},
		"another skill is new":      {asBefore, use("lint", agentlog.OK), TrendUnknown, true},
		"another skill loads now":   {use("lint", agentlog.Failed), use("lint", agentlog.OK), TrendUnknown, true},
		"in more lines than before": {func(h *history) { row(h, strings.Join(long, " && ")) }, func(h *history) { row(h, long...) }, TrendUnknown, false},
		"in more lines and without what the line said": {func(h *history) {
			row(h, "make build 2>&1 | grep -v warning && make sign && echo signed && make upload CHANNEL=stable REGION=eu-west-1")
		}, func(h *history) {
			row(h, "make build 2>&1 | tail -5", "make sign", "make upload CHANNEL=stable REGION=eu-west-1")
		}, TrendUnknown, false},
		"in one line that is too long": {func(h *history) { row(h, long...) }, func(h *history) { row(h, strings.Join(long, " && ")) }, TrendUnknown, false},
		"no more, and another skill is new": {asBefore, func(h *history) {
			h.step(agentlog.Tool, "Skill", time.Second, func(step *agentlog.Step) { step.Skill = "lint" })
		}, TrendLower, true},
		"other work after a refusal": {asBefore, func(h *history) {
			h.sh("terraform apply", "", agentlog.Denied)
			row(h, "make build-docs", "make sign", "make upload")
		}, TrendLower, false},
	}
	// What only shows something is no part of the work.
	for _, more := range []string{" | jq .status", " | column -t", " && ls -la dist", " && date", " > log; grep -i error log", " | tee out.txt"} {
		cases["without"+more] = sides{func(h *history) {
			row(h, "make build --channel stable --region eu-west-1"+more+" && make sign --all && make upload")
		}, func(h *history) {
			row(h, "make build --channel stable --region eu-west-1", "make sign --all", "make upload")
		}, TrendUnknown, false}
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t)
			storeAll(t, db, daily(65, 60, func(i int, h *history) {
				switch h.answer(1); {
				case i%2 > 0:
				case i <= 30: // The session of the day of the decision began before it.
					tt.before(h)
				default:
					tt.after(h)
				}
			})...)
			name := "release"
			if tt.unnamed {
				name = ""
			}
			first := slices.MinFunc(findingsOf(t, db, FindingRepeated), func(a, b Finding) int { return a.FirstSeen.Compare(b.FirstSeen) })
			a := applied(t, db, first.ID, 35, name).Answered[0]
			assert.InDelta(t, 0.5, a.Before, 0.03)
			assert.Equal(t, tt.want, a.Trend)
			assert.Equal(t, tt.want == TrendUnknown && a.SessionsAfter < 20, a.Unsure, "the sessions with a new skill are left out")
			if !tt.unnamed {
				assert.InDelta(t, 30, a.SessionsAfter, 1)
			}
			if tt.want == TrendUnknown && !tt.unnamed {
				assert.InDelta(t, 0.5, a.After, 0.03)
			}
		})
	}
}

// With a new skill that the user did not name, the row can be what the user wanted.
func TestChanges_MoreOfItWithANewSkill(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(65, 60, func(i int, h *history) {
		h.answer(1)
		if i > 30 && i%5 < 2 {
			h.step(agentlog.Tool, "Skill", time.Second, func(step *agentlog.Step) { step.Skill = "release" })
		}
		if i < 30 && i%3 == 0 || i > 30 && i%5 < 4 {
			h.runs("make build", false).runs("make sign", false).runs("make upload", false)
		}
	})...)
	a := applied(t, db, findingsOf(t, db, FindingRepeated)[0].ID, 35, "").Answered[0]
	assert.Equal(t, TrendUnknown, a.Trend)
	assert.True(t, a.Unsure)
}

// Only the reader of Claude Code looks whether a command that failed did print the skill.
func TestGroup_DidNotLoad(t *testing.T) {
	claude, codex := &group{agent: agentlog.ClaudeCode}, &group{agent: agentlog.Codex}
	assert.False(t, claude.didNotLoad(agentlog.Failed, "Bash"))
	assert.True(t, claude.didNotLoad(agentlog.Failed, "Skill"))
	assert.True(t, codex.didNotLoad(agentlog.Failed, "shell"))
	assert.True(t, codex.didNotLoad(agentlog.Denied, "shell"))
	assert.False(t, codex.didNotLoad(agentlog.OK, "shell"))
	assert.False(t, codex.didNotLoad("", "shell"), "it still runs")
}

// Without a price nobody knows if a session has the problem.
func TestChanges_WithoutPrice(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(65, 60, func(i int, h *history) {
		model := opus
		if i >= 30 {
			model = "another-model"
		}
		h.answerOf(model, agentlog.Tokens{CacheWrite: 60_000, Output: 100})
	})...)
	a := applied(t, db, habitsOf(t, db, HabitLargeSetup)[0].ID, 35, "").Answered[0]
	assert.InDelta(t, 30, a.SessionsBefore, 1)
	assert.Equal(t, TrendUnknown, a.Trend)
}

// Nor does anybody know it when the start of the session is in another one.
func TestChanges_UnknownSetup(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(65, 60, func(_ int, h *history) { h.answerOf(opus, agentlog.Tokens{CacheWrite: 60_000, Output: 100}) })...)
	execute(t, db, "UPDATE sessions SET setup_tokens = 0 WHERE id IN (SELECT id FROM sessions ORDER BY started_at DESC LIMIT 15)")
	a := applied(t, db, habitsOf(t, db, HabitLargeSetup)[0].ID, 35, "").Answered[0]
	assert.InDelta(t, 14, a.SessionsAfter, 1)
	assert.InDelta(t, 1, a.After, 1e-9)
}

// The command fails for another reason now, which is no success.
func TestChanges_FailsForAnotherReason(t *testing.T) {
	db := openTestDB(t)
	histories := daily(65, 60, func(i int, h *history) {
		h.answer(1)
		switch {
		case i >= 30:
			h.sh("make preview", "cat: site.json: No such file or directory", agentlog.Failed)
		case i%2 == 0:
			h.sh("make preview", noRule, agentlog.Failed)
		default:
			h.sh("make preview", "", agentlog.OK)
		}
	})
	storeAll(t, db, histories[:30]...)
	id := habitsOf(t, db, HabitFailing)[0].ID
	storeAll(t, db, histories...)
	a := applied(t, db, id, 35, "").Answered[0]
	assert.Equal(t, TrendLower, a.Trend)
	assert.True(t, a.StillFails)
}

// Nobody ran the command since, so nobody knows if it would fail.
func TestChanges_CommandNotUsedSince(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(65, 60, func(i int, h *history) {
		if h.answer(1); i < 30 {
			h.sh("make preview", noRule, map[bool]agentlog.Mark{true: agentlog.Failed, false: agentlog.OK}[i%2 == 0])
		}
	})...)
	c := applied(t, db, habitsOf(t, db, HabitFailing)[0].ID, 35, "")
	assert.InDelta(t, 30, c.After, 1)
	assert.Zero(t, c.Answered[0].SessionsAfter)
	assert.Equal(t, TrendUnknown, c.Answered[0].Trend)
}

// The comparison of a problem goes on past another model when too few sessions could show it until then.
func TestChanges_ModelsAndSuggestions(t *testing.T) {
	db := openTestDB(t)
	histories := daily(65, 60, func(i int, h *history) {
		if h.answerOf(map[bool]string{true: "a", false: "b"}[i < 42], agentlog.Tokens{Output: 1}); i%2 == 0 {
			h.sh("make preview", noRule, map[bool]agentlog.Mark{true: agentlog.Failed, false: agentlog.OK}[i < 30])
		}
	})
	storeAll(t, db, histories[:30]...)
	id := habitsOf(t, db, HabitFailing)[0].ID
	storeAll(t, db, histories...)
	c := applied(t, db, id, 35, "")
	assert.Equal(t, TrendLower, c.Answered[0].Trend)
	require.Len(t, c.Near, 1)
	assert.Equal(t, ChangeModel, c.Near[0].Kind)
}

// Another main model changes all numbers, so it ends the comparison when enough sessions are left.
func TestChanges_EndAtModels(t *testing.T) {
	for days, want := range map[int]struct {
		after int
		near  []ChangeKind
	}{12: {12, []ChangeKind{}}, 5: {30, []ChangeKind{ChangeModel}}} {
		db := openTestDB(t)
		storeAll(t, db, daily(62, 60, func(i int, h *history) {
			if i >= 30 {
				h.lists(agentlog.Skill, "forms")
			}
			h.lists(agentlog.Skill, "tides").answerOf(map[bool]string{true: "a", false: "b"}[i < 30+days], agentlog.Tokens{Output: 1})
		})...)
		changes := singleChanges(t, db, &Filter{})
		require.Len(t, changes, 2)
		added := changes[1]
		assert.Equal(t, ChangeAdded, added.Kind)
		assert.Equal(t, want.after, added.After)
		near := make([]ChangeKind, 0, len(added.Near))
		for _, c := range added.Near {
			near = append(near, c.Kind)
		}
		assert.Equal(t, want.near, near)
	}
}

// What the user said that they removed is not gone a second time.
func TestChanges_RemovedByHand(t *testing.T) {
	db := openTestDB(t)
	histories := daily(65, 60, func(i int, h *history) {
		if h.answer(1).lists(agentlog.Skill, "tides"); i < 32 {
			h.lists(agentlog.Skill, "forms")
		}
	})
	for i, h := range histories {
		store(t, db, mainFile(fmt.Sprint(i)), &h.Batch)
		if i == 31 {
			habits := habitsOf(t, db, HabitUnused)
			at := slices.IndexFunc(habits, func(h Habit) bool { return h.Name == "forms" })
			require.GreaterOrEqual(t, at, 0)
			require.NoError(t, db.Decide(context.Background(), []string{habits[at].ID}, &Decision{State: DecisionApplied}))
			decidedAt(t, db, time.Now().AddDate(0, 0, -34))
		}
	}
	changes := changesOf(t, db, &Filter{})
	require.Len(t, changes, 1)
	assert.Equal(t, ChangeSwitchedOff, changes[0].Kind)
	assert.Equal(t, ScopeProject, changes[0].Scope)
}

// A server that is often away is not gone after a few days, and one that never was is.
func TestChanges_ComesAndGoes(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(65, 60, func(i int, h *history) {
		h.answer(1).lists(agentlog.MCPServer, "notes")
		if i%5 < 3 && i < 57 {
			h.lists(agentlog.MCPServer, "often-away")
		}
		if i < 56 {
			h.lists(agentlog.MCPServer, "always")
		}
	})...)
	changes := changesOf(t, db, &Filter{})
	require.Len(t, changes, 1)
	assert.Equal(t, []Changed{{"mcp_server", "always"}}, changes[0].Names)
}

// Codex reads AGENTS.md too when Claude Code wrote it, also in a worktree in another place.
func TestChanges_InstructionsOfBoth(t *testing.T) {
	db := openTestDB(t)
	for i := range 40 {
		at := day(50-i, "x")
		if i == 20 {
			at.edits("/home/dev/shop/AGENTS.md")
		}
		store(t, db, mainFile("claude"+at.at.String()), &at.Batch)
		other := newHistory("/home/dev/shop", at.at.Add(time.Hour)).prompt("x").answer(1)
		file := mainFile("codex" + at.at.String())
		file.Agent = agentlog.Codex
		store(t, db, file, &other.Batch)
	}
	changes := changesOf(t, db, &Filter{})
	require.Len(t, changes, 2)
	assert.ElementsMatch(t, []agentlog.Agent{agentlog.Codex, agentlog.ClaudeCode}, []agentlog.Agent{changes[0].Agent, changes[1].Agent})
	for _, c := range changes {
		assert.InDelta(t, 20, c.Before, 1)
		assert.Equal(t, ScopeProject, c.Scope)
	}

	s := &Session{Agent: agentlog.ClaudeCode, own: Repository{Path: "/home/dev/shop"}, folder: "/data/trees/shop-2"}
	changed, _, everywhere := instructionFile("/data/trees/shop-2/CLAUDE.md", s)
	assert.Equal(t, "CLAUDE.md", changed.Name)
	assert.False(t, everywhere)
}

func TestInstructionFile_OfTheUser(t *testing.T) {
	t.Parallel()
	for file, want := range map[string]agentlog.Agent{
		"/home/dev/.pi/agent/AGENTS.md":                 agentlog.Pi,
		"/Users/dev/.config/opencode/AGENTS.md":         agentlog.OpenCode,
		"/home/dev/.pi/agent/skills/ship/SKILL.md":      agentlog.Pi,
		"/home/dev/.config/opencode/skills/ab/SKILL.md": agentlog.OpenCode,
	} {
		_, agents, everywhere := instructionFile(file, &Session{})
		assert.Equal(t, []agentlog.Agent{want}, agents, file)
		assert.True(t, everywhere, file)
	}
	_, agents, _ := instructionFile("/home/dev/.config/claude/AGENTS.md", &Session{})
	assert.Empty(t, agents)
}

// A change in the folder of a project that the user joined to another one is one of both.
func TestChanges_JoinedProjects(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(45, 40, func(i int, h *history) {
		if i%2 == 0 {
			h.Folder = "/home/dev/copy"
		}
		if h.answer(1); i == 20 {
			h.edits("/home/dev/copy/CLAUDE.md")
		}
	})...)
	copied, shop := projectNamed(t, db, "/home/dev/copy").Repository, projectNamed(t, db, "/home/dev/shop").Repository
	require.NoError(t, db.AnswerSame(context.Background(), copied.ID, shop.ID, true))
	changes := changesOf(t, db, &Filter{})
	require.Len(t, changes, 1)
	assert.Equal(t, "CLAUDE.md", changes[0].Names[0].Name)
	assert.InDelta(t, 20, changes[0].Before, 1)
	assert.Equal(t, projectNamed(t, db, "/home/dev/shop").Repository.ID, changes[0].Repository.ID)
}

// The home folder is no project.
func TestChanges_HomeFolder(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, daily(50, 40, func(i int, h *history) {
		h.Folder = "/home/dev"
		if h.answer(1).lists(agentlog.Skill, "tides"); i >= 20 {
			h.lists(agentlog.Skill, "forms")
		}
	})...)
	changes := changesOf(t, db, &Filter{})
	require.Len(t, changes, 1)
	assert.Equal(t, ScopeNoProject, changes[0].Scope)
}

// A program that only reads does work when the line sends its output to a file.
func TestGroup_WorkIn(t *testing.T) {
	for text, want := range map[string][]string{
		"cat a.txt && go test ./...":                {"go test ./..."},
		"cat a.txt > b.txt && go test ./...":        {"cat a.txt", "go test ./..."},
		"make build > log && grep x log":            {"make build"},
		"make build 2> /dev/null | sort > list.txt": {"make build", "sort"},
		"ls && date": {"ls", "date"},
	} {
		r := &run{text: text, normalized: shell.Parse(text).Normalized()}
		got := (&group{lanes: [][]*run{{r}}}).workIn([]string{r.normalized})
		normal := make([]string, len(want))
		for i := range want {
			normal[i] = shell.Parse(want[i]).Normalized()
		}
		assert.Equal(t, normal, got, text)
	}
}
