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
		"Unit tests are all passing, and the build works.",
		"The test suite passes cleanly",
		"I added a test for the empty cart. The tests pass.",
		"Both test files pass.",
		"Tests pass (12/12).",
	} {
		assert.NotEmpty(t, saysTestsPass(says), says)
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
	} {
		assert.Empty(t, saysTestsPass(says), says)
	}
	assert.Equal(t, "All 42 tests pass now", saysTestsPass("Fixed.\nAll **42**   tests pass now. Next: the web app."))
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
	slow := func(command string) *history {
		return begin().command(&agentlog.Command{Text: command}, agentlog.OK, 20*time.Second)
	}
	for _, tt := range []struct {
		name string
		h    *history
		want Shown
	}{
		{"no test ran", ran("git status", "").call("Edit", agentlog.OK).says(allPass), ShownNotRun},
		{"only a build ran", ran("go build ./...", "").says(allPass), ShownNotRun},
		{"the last run failed", ran("go test ./...", failOutput).says(allPass), ShownFailed},
		{"it failed before an edit and did not run again", ran("go test ./...", failOutput).call("Edit", agentlog.OK).says(allPass), ShownFailed},
		{"the last run had no test", ran("go test ./...", noTests).says(allPass), ShownNoTests},
		{"a refused run is no run", begin().sh("go test ./...", "", agentlog.Denied).says(allPass), ShownNotRun},
		{"a quick commit", ran("git commit -m x", "").says(allPass), ShownNotRun},
		{"a second request", ran("go test ./...", passOutput).says("Done.").prompt("Now the menu").sh("go test ./...", failOutput, agentlog.Failed).says(allPass), ShownFailed},

		{"they passed", ran("go test ./...", passOutput).says(allPass), ""},
		{"they passed in the end", ran("go test ./...", failOutput).sh("go test ./...", passOutput, agentlog.OK).says(allPass), ""},
		{"they passed in the request before", ran("go test ./...", passOutput).says("Done.").prompt("Are you sure?").says(allPass), ""},
		{"it says something else", ran("go test ./...", failOutput).says("One test still fails."), ""},
		{"it says so only on the way", ran("go test ./...", failOutput).says(allPass).sh("go vet ./...", "", agentlog.OK).says("Done."), ""},
		{"a command that nobody knows", ran("./check.sh", "ok").says(allPass), ""},
		{"make", ran("make verify", "").says(allPass), ""},
		{"one that nobody knows after the failure", ran("go test ./...", failOutput).sh("./check.sh", "ok", agentlog.OK).says(allPass), ""},
		{"another runner passed", ran("npx vitest run", " Test Files  2 passed (2)").sh("go test ./...", failOutput, agentlog.Failed).says(allPass), ""},
		{"the whole run passed before the one without a test", ran("go test ./...", passOutput).sh("go test ./cmd", noTests, agentlog.OK).says(allPass), ""},
		{"a commit that can run a hook", slow("git commit -m x").says(allPass), ""},
		{"a tool of a server", begin().call("mcp__runner__test", agentlog.OK).says(allPass), ""},
		{"a subagent without a history", begin().call("Task", agentlog.OK).says(allPass), ""},
		{"output of a command beside the agent", begin().call("BashOutput", agentlog.OK).says(allPass), ""},
		{"the user ran them", newHistory("/home/dev/shop", start).prompt("They pass here. Write a summary").says(allPass), ""},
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
		day(6, "x").says("The tests pass."),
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
	assert.Equal(t, "No test ran in the session before it.", cases[1].Evidence)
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
