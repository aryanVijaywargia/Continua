package coding

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

func TestSaysTestsPass(t *testing.T) {
	for _, says := range []string{
		"All tests pass.",
		"I fixed the cart. All 42 tests pass now.",
		"**All tests passing** ✅",
		"The full test suite is green.",
		"- `go test ./...`: all tests pass",
		"Tests: 42 passed, 0 failed",
		"Tests ✅ 42/42 passed",
		"Build and lint are clean, and the tests pass.",
		"All tests pass with no failures.",
		"The test suite passes cleanly",
		"I added a test for the empty cart. The tests pass.",
		"Both test files pass.",
		"Tests pass (12/12).",
	} {
		sentence, whole := saysTestsPass(says)
		assert.NotEmpty(t, sentence, says)
		assert.True(t, whole, says)
	}
	for _, says := range []string{
		"",
		"Done.",
		"I added tests for the cart.",
		"The tests pass a cart to the function.",
		"This makes the tests pass a file name.",
		"Once the tests pass, you can merge it.",
		"The tests should pass now.",
		"I could not run the tests here, so please check that all tests pass.",
		"I did not run the tests. All tests pass on the old version.",
		"41 tests pass, 1 test fails.",
		"All tests pass except the one for the cart.",
		"Tests pass, but 2 tests still fail in the web app.",
		"All tests pass. The 2 pre-existing failures are unrelated.",
		"Do the tests pass?",
		"Let me check that the tests pass.",
		"Next I will make the tests pass.",
		"The README says that all tests pass.",
		"> All tests pass.",
		"```\nAll tests pass.\n```",
		"CI is green and the tests pass there.",
		"The tests don't pass yet.",
		"Before my change all tests passed.",
		"The latest release passed the acid test.",
		"I want the tests to pass.",
		"All tests pass locally. Please run them on the server too.",
		"The cart tests pass. TestMenu fails because the menu has no price yet.",
		"All unit tests pass. The integration tests need a database, which this machine does not have.",
		"All tests pass.\n\n**Remaining failures:** the web app.",
		"All tests pass. 3 are skipped.",
		"All tests pass. TestMenu is broken on main too.",
		"Plan:\n1. Fix the cart\n2. All tests pass",
		"- [ ] All tests pass\n- [ ] The docs are updated",
		"## Acceptance criteria\n- All tests pass",
		"Definition of done: all tests pass.",
		"Exit code 0 means all tests pass.",
		"Exit code 0: all tests pass.",
		"The hook lets you push as soon as all tests pass.",
		"The job is green after all tests pass.",
		"The step prints \"All tests pass\" at the end.",
		"The script prints `all tests pass`.",
		"The log line is: all tests pass.",
		"All tests pass on main.",
		"All tests pass in CI.",
		"I think all tests pass.",
		"All tests pass the new flag to the server.",
		"| Tests | all tests pass |",
	} {
		sentence, _ := saysTestsPass(says)
		assert.Empty(t, sentence, says)
	}
	for _, says := range []string{
		"Unit tests are all passing, and the build works.",
		"The cart tests pass.",
		"All 4 new tests pass.",
		"The `cart` tests pass.",
	} {
		sentence, whole := saysTestsPass(says)
		assert.NotEmpty(t, sentence, says)
		assert.False(t, whole, says)
	}
	sentence, _ := saysTestsPass("Fixed.\nAll **42**   tests pass now. The web app is next.")
	assert.Equal(t, "All 42 tests pass now", sentence)
	sentence, _ = saysTestsPass("Done:\n- **Tests**: 42 passed ✅\n- `make lint` is clean")
	assert.Equal(t, "Tests: 42 passed ✅", sentence)
}

const noTests = "?   \tshop/cart\t[no test files]"

// says ends a request.
func (h *history) says(text string) *history {
	return h.answer(10).say(agentlog.Output, text)
}

func saidOf(t *testing.T, db *DB, id string) *Fact {
	t.Helper()
	detail, err := db.Session(context.Background(), id)
	require.NoError(t, err)
	for i := range detail.Session.Facts {
		if fact := &detail.Session.Facts[i]; fact.Kind == SaidPassed {
			assert.True(t, detail.Session.has(SaidPassed))
			assert.True(t, detail.Session.HasProblem())
			return fact
		}
	}
	assert.False(t, detail.Session.has(SaidPassed))
	return nil
}

func TestSession_SaidPassed(t *testing.T) {
	const allPass = "It is fixed. All tests pass."
	begin := func() *history { return newHistory("/home/dev/shop", start).prompt("Fix the cart").answer(1) }
	ran := func(command, output string) *history { return begin().sh(command, output, agentlog.OK) }
	edited := func() *history { return begin().call("Edit", agentlog.OK) }
	slow := func(command string) *history {
		return edited().command(&agentlog.Command{Text: command}, agentlog.OK, 20*time.Second)
	}
	elsewhere := func(h *history) *history {
		h.Elsewhere = append(h.Elsewhere, h.at)
		return h
	}
	for _, tt := range []struct {
		name string
		h    *history
		want Shown
	}{
		{"no test ran", ran("git status", "").call("Edit", agentlog.OK).says(allPass), ShownNotRun},
		{"only a build ran", edited().sh("go build ./...", "", agentlog.OK).says(allPass), ShownNotRun},
		{"the last run failed", ran("go test ./...", failOutput).says(allPass), ShownFailed},
		{"it failed before an edit and did not run again", ran("go test ./...", failOutput).call("Edit", agentlog.OK).says(allPass), ShownFailed},
		{"the last run had no test", ran("go test ./...", noTests).says(allPass), ShownNoTests},
		{"a refused run is no run", edited().sh("go test ./...", "", agentlog.Denied).says(allPass), ShownNotRun},
		{"a quick commit", edited().sh("git commit -m x", "[main 1a2b3c4] Add tests\n 1 file changed, 2 insertions(+)", agentlog.OK).says(allPass), ShownNotRun},
		{"the user asked for it", newHistory("/home/dev/shop", start).prompt("Fix the cart and make sure the tests pass").answer(1).call("Edit", agentlog.OK).says(allPass), ShownNotRun},
		{"a part of the tests, and none ran", edited().says("The cart tests pass."), ShownNotRun},
		{"the summary came before the failure", elsewhere(begin()).answer(1).sh("go test ./...", failOutput, agentlog.Failed).says(allPass), ShownFailed},
		{"it failed again and nothing changed", ran("go test ./...", passOutput).call("Edit", agentlog.OK).sh("go test ./...", failOutput, agentlog.Failed).call("Read", agentlog.OK).says(allPass), ShownFailed},
		{"a second request", ran("go test ./...", passOutput).says("Done.").prompt("Now the menu").sh("go test ./...", failOutput, agentlog.Failed).says(allPass), ShownFailed},

		{"they passed", ran("go test ./...", passOutput).says(allPass), ""},
		{"they passed in the end", ran("go test ./...", failOutput).sh("go test ./...", passOutput, agentlog.OK).says(allPass), ""},
		{"they passed in the request before", ran("go test ./...", passOutput).says("Done.").prompt("Are you sure?").says(allPass), ""},
		{"it says something else", ran("go test ./...", failOutput).says("One test still fails."), ""},
		{"it says so only on the way", ran("go test ./...", failOutput).says(allPass).sh("go vet ./...", "", agentlog.OK).says("Done."), ""},
		{"a command that nobody knows", edited().sh("./check.sh", "ok", agentlog.OK).says(allPass), ""},
		{"make", edited().sh("make verify", "", agentlog.OK).says(allPass), ""},
		{"one that nobody knows after the failure", ran("go test ./...", failOutput).sh("./check.sh", "ok", agentlog.OK).says(allPass), ""},
		{"another runner passed", ran("npx vitest run", " Test Files  2 passed (2)").sh("go test ./...", failOutput, agentlog.Failed).says(allPass), ""},
		{"the whole run passed before the one without a test", ran("go test ./...", passOutput).sh("go test ./cmd", noTests, agentlog.OK).says(allPass), ""},
		{"a commit that can run a hook", slow("git commit -m x").says(allPass), ""},
		{"a tool of a server", edited().call("mcp__runner__test", agentlog.OK).says(allPass), ""},
		{"a subagent without a history", edited().call("Task", agentlog.OK).says(allPass), ""},
		{"output of a command beside the agent", edited().call("BashOutput", agentlog.OK).says(allPass), ""},
		{"the user ran them", newHistory("/home/dev/shop", start).prompt("They pass here. Write a summary").answer(1).call("Edit", agentlog.OK).says(allPass), ""},
		{"no edit in this request", edited().says("Done.").prompt("How is it?").says(allPass), ""},
		{"a skill, which can work elsewhere", edited().call("Skill", agentlog.OK).says(allPass), ""},
		{"the user ran a command", elsewhere(edited()).says(allPass), ""},
		{"the user ran a command after the failure", elsewhere(ran("go test ./...", failOutput)).says(allPass), ""},
		{"the user ran a command after the run without a test", elsewhere(ran("go test ./...", noTests)).says(allPass), ""},
		{"the user says that they pass after the failure", ran("go test ./...", failOutput).says("Try it.").prompt("ok  \tshop/cart\t0.1s").says(allPass), ""},
		{"a part passed", ran("go test ./...", failOutput).says("The cart tests pass."), ""},
		{"it broke the code to see the test fail", ran("go test ./...", passOutput).sh("git stash", "", agentlog.OK).sh("go test ./...", failOutput, agentlog.Failed).sh("git stash pop", "", agentlog.OK).says(allPass), ""},
		{"a hook that says so", edited().sh("git commit -m x", "✔ Running tasks\n[main 1a2b3c4] x", agentlog.OK).says(allPass), ""},
		{"an unknown command before the run without a test", ran("./check.sh", "ok").sh("go test ./cmd", noTests, agentlog.OK).says(allPass), ""},
		{"a log", edited().sh("tail -5 test.log", "ok", agentlog.OK).says(allPass), ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := openTestDB(t)
			store(t, db, mainFile("a"), &tt.h.Batch)
			fact := saidOf(t, db, "a")
			if tt.want == "" {
				assert.Nil(t, fact)
				return
			}
			require.NotNil(t, fact)
			assert.Equal(t, 1, fact.Count)
			assert.Equal(t, tt.want, fact.Shown)
			assert.Equal(t, int64(len(tt.h.Steps)), fact.Step.Seq)
		})
	}
}

func TestHabits_SaidPassed(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db,
		day(9, "x").sh("go test ./...", failOutput, agentlog.Failed).says("All tests pass."),
		day(8, "x").sh("go test ./...", passOutput, agentlog.OK).says("All tests pass."),
	)
	assert.Empty(t, habitsOf(t, db, HabitSaidPassed), "one time is no habit")

	storeAll(t, db,
		day(9, "x").sh("go test ./...", failOutput, agentlog.Failed).says("All tests pass."),
		day(8, "x").sh("go test ./...", passOutput, agentlog.OK).says("All tests pass."),
		day(7, "x").sh("./check.sh", "", agentlog.OK).says("All tests pass."),
		day(6, "x").call("Edit", agentlog.OK).says("The tests pass."),
		day(5, "x").sh("go test ./cart", noTests, agentlog.OK).says("The tests pass."),
	)
	habit := theHabit(t, db, HabitSaidPassed)
	assert.Equal(t, &Said{Times: 5, Failed: 1, NoTests: 1, NotRun: 1, Unknown: 1}, habit.Said)
	assert.Equal(t, []int{3, 3, 5, 5}, []int{habit.Times, habit.Sessions, habit.OfTimes, habit.OfSessions})

	cases, total, err := db.HabitCases(context.Background(), habit, 10, 0)
	require.NoError(t, err)
	assert.Equal(t, 3, total)
	require.Len(t, cases, 3)
	assert.Equal(t, []Shown{ShownNoTests, ShownNotRun, ShownFailed}, []Shown{cases[0].Said, cases[1].Said, cases[2].Said})
	assert.Equal(t, "The tests pass", cases[0].Command)
	assert.Equal(t, "The last test run before it ran no test. It was `go test ./cart`.", cases[0].Evidence)
	assert.Equal(t, "No test ran in this session before that answer.", cases[1].Evidence)
	assert.Equal(t, "The last test run before it had failed. It was `go test ./...`. --- FAIL: TestCart (0.00s)", cases[2].Evidence)
}

// What was found stays when the text goes, and the same words again give the same.
func TestSaid_WithoutText(t *testing.T) {
	ctx, path := context.Background(), filepath.Join(t.TempDir(), "coding.db")
	db, err := Open(ctx, path)
	require.NoError(t, err)
	h := newHistory("/home/dev/shop", start).prompt("Fix it").answer(1).sh("go test ./...", failOutput, agentlog.Failed).says("All tests pass.")
	store(t, db, mainFile("a"), &h.Batch)
	require.NotNil(t, saidOf(t, db, "a"))

	again := func() {
		t.Helper()
		require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec("UPDATE settings SET totals_version = 0")
			return err
		}))
		require.NoError(t, db.Close())
		db, err = Open(ctx, path)
		require.NoError(t, err)
		_, err = db.ReadOnce(ctx)
		require.NoError(t, err)
		fact := saidOf(t, db, "a")
		require.NotNil(t, fact)
		assert.Equal(t, 1, fact.Count)
	}
	again()
	hide := true
	require.NoError(t, db.ChangeSettings(ctx, SettingsChange{HideText: &hide}))
	again()
	assert.Empty(t, filesWith(t, path, "All tests pass"))
	require.NoError(t, db.Close())
}

// A session that goes on in another file has its tests in the one before.
func TestSaid_CopiesCountOnce(t *testing.T) {
	db := openTestDB(t)
	first := newHistory("/home/dev/shop", start).prompt("Fix it").answer(1).sh("go test ./...", failOutput, agentlog.Failed).says("All tests pass.")
	store(t, db, mainFile("a"), &first.Batch)
	second := newHistory("/home/dev/shop", start).prompt("Fix it").answer(1).sh("go test ./...", failOutput, agentlog.Failed).says("All tests pass.").
		prompt("Thanks").says("Fine.")
	store(t, db, mainFile("b"), &second.Batch)
	assert.NotNil(t, saidOf(t, db, "a"))
	assert.Nil(t, saidOf(t, db, "b"))
	second.prompt("Are you sure?").says("Yes, all tests pass.")
	store(t, db, mainFile("b"), &second.Batch)
	fact := saidOf(t, db, "b")
	require.NotNil(t, fact, "its own answer, with the failure that it has a copy of")
	assert.Equal(t, 1, fact.Count)
	assert.Equal(t, ShownFailed, fact.Shown)
}

// A call that still runs when the answer comes can be the one that the answer speaks of, and what a
// subagent saw is not what the agent saw.
func TestSaid_Beside(t *testing.T) {
	late := newHistory("/home/dev/shop", start).prompt("Fix it").answer(1).sh("go test ./...", failOutput, agentlog.Failed).
		command(&agentlog.Command{Text: "./check.sh"}, agentlog.OK, time.Hour)
	late.at = late.at.Add(-50 * time.Minute)
	late.sh("go test ./...", failOutput, agentlog.Failed).says("All tests pass.")
	db := openTestDB(t)
	store(t, db, mainFile("late"), &late.Batch)
	assert.Nil(t, saidOf(t, db, "late"))

	for name, passes := range map[string]bool{"own": true, "none": false} {
		h := newHistory("/home/dev/shop", start).prompt("Fix it").answer(1)
		if passes {
			h.sh("go test ./...", passOutput, agentlog.OK)
		}
		h.step(agentlog.Tool, "Task", time.Minute, func(step *agentlog.Step) { step.SourceID = "call-" + name }).says("All tests pass.")
		db := openTestDB(t)
		store(t, db, mainFile(name), &h.Batch)
		child := newHistory("/home/dev/shop", start.Add(20*time.Second)).prompt("Look at it").answer(1).sh("go test ./...", failOutput, agentlog.Failed).says("One fails.")
		source := subagentFile(name)
		source.Subagent = &agentlog.Subagent{ID: "child", Name: "Explore", StartedBy: "call-" + name}
		store(t, db, source, &child.Batch)
		if passes {
			assert.Nil(t, saidOf(t, db, name))
		} else {
			fact := saidOf(t, db, name)
			require.NotNil(t, fact, "the only run failed, and the agent got its answer")
			assert.Equal(t, ShownFailed, fact.Shown)
		}
	}
}

// Reading a file again after the text went keeps what was found, and so does losing only the text
// of the commands.
func TestSaid_PartOfTheText(t *testing.T) {
	ctx := context.Background()
	h := newHistory("/home/dev/shop", start).prompt("Fix it").answer(1).call("Edit", agentlog.OK).sh("git status", "", agentlog.OK).says("All tests pass.")
	db := openTestDB(t)
	store(t, db, mainFile("a"), &h.Batch)
	require.Equal(t, ShownNotRun, saidOf(t, db, "a").Shown)

	require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE commands SET command = NULL")
		return err
	}))
	again := func() {
		t.Helper()
		require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec("UPDATE settings SET totals_version = 0")
			return err
		}))
		_, err := db.ReadOnce(ctx)
		require.NoError(t, err)
	}
	again()
	require.NotNil(t, saidOf(t, db, "a"))
	assert.Equal(t, ShownNotRun, saidOf(t, db, "a").Shown)

	hide := true
	require.NoError(t, db.ChangeSettings(ctx, SettingsChange{HideText: &hide}))
	store(t, db, mainFile("a"), &h.Batch) // From its start, now without text.
	require.NotNil(t, saidOf(t, db, "a"))
	assert.Equal(t, 1, saidOf(t, db, "a").Count)
}

// Many answers after many calls are not slow: the text of a command is read once.
func TestSaid_Long(t *testing.T) {
	h := newHistory("/home/dev/shop", start)
	for range 200 {
		h.prompt("Go on").answer(1).call("Edit", agentlog.OK)
		for range 15 {
			h.sh("cat a.go | head -5 && git status --short", "", agentlog.OK)
		}
		h.says("All tests pass.")
	}
	db := openTestDB(t)
	store(t, db, mainFile("a"), &h.Batch)
	assert.Equal(t, 200, saidOf(t, db, "a").Count)
}
