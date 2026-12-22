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

func (h *history) check(verdict string) *history {
	return h.command(&agentlog.Command{Text: "make test", CheckTool: "make test", CheckVerdict: verdict}, agentlog.OK, time.Second)
}

func (h *history) fails(command string) *history {
	return h.command(&agentlog.Command{Text: command}, agentlog.Failed, time.Second)
}

func (h *history) runs(command string, readsOnly bool) *history {
	return h.command(&agentlog.Command{Text: command, ReadsOnly: readsOnly}, agentlog.OK, time.Second)
}

func (h *history) call(name string, mark agentlog.Mark) *history {
	return h.step(agentlog.Tool, name, time.Second, func(step *agentlog.Step) { step.Mark = mark })
}

func problemsOf(t *testing.T, db *DB, id string) (failing, again *Fact) {
	t.Helper()
	detail, err := db.Session(context.Background(), id)
	require.NoError(t, err)
	for i := range detail.Session.Facts {
		switch fact := &detail.Session.Facts[i]; fact.Kind {
		case EndedFailing:
			failing = fact
		case FailedAgain:
			again = fact
		}
	}
	assert.Equal(t, failing != nil, detail.Session.has(EndedFailing))
	assert.Equal(t, again != nil, detail.Session.has(FailedAgain))
	return failing, again
}

func TestSession_EndedFailing(t *testing.T) {
	begin := func() *history { return newHistory("/home/dev/shop", start).prompt("Fix it").answer(1) }
	for _, tt := range []struct {
		name string
		h    *history
		seq  int64
	}{
		{"the last check failed", begin().check("passed").check("failed").answer(1), 3},
		{"a later one passed", begin().check("failed").check("passed"), 0},
		{"nobody knows how a later one ended", begin().check("failed").check("unknown"), 0},
		{"a later one has no result", begin().check("failed").command(&agentlog.Command{Text: "make test"}, agentlog.NoResult, time.Second), 0},
		{"a later one was stopped", begin().check("failed").command(&agentlog.Command{Text: "make test | tail"}, agentlog.Interrupted, time.Second), 0},
		{"another command was stopped", begin().check("failed").command(&agentlog.Command{Text: "npm start"}, agentlog.Interrupted, time.Second), 2},
		{"a command that is no check", begin().fails("cat gone"), 0},
		{"still at work", newHistory("/home/dev/shop", time.Now().Add(-time.Minute)).prompt("Fix it").answer(1).check("failed"), 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := openTestDB(t)
			store(t, db, mainFile("a"), &tt.h.Batch)
			failing, _ := problemsOf(t, db, "a")
			if tt.seq == 0 {
				assert.Nil(t, failing)
				return
			}
			require.NotNil(t, failing)
			assert.Equal(t, "make test", failing.Label)
			assert.Equal(t, tt.seq, failing.Step.Seq)
		})
	}
}

func TestSession_FailedAgain(t *testing.T) {
	begin := func() *history { return newHistory("/home/dev/shop", start).prompt("Start it").answer(1) }
	const command = "npm start"
	for _, tt := range []struct {
		name  string
		h     *history
		times int
		seq   int64
	}{
		{"three times", begin().fails(command).answer(1).fails(command).fails(command), 3, 2},
		{"twice", begin().fails(command).fails(command), 0, 0},
		{"it only looked at files between", begin().fails(command).call("Read", agentlog.OK).runs("ls", true).fails(command).fails(command), 3, 2},
		{"an edit between", begin().fails(command).fails(command).call("Edit", agentlog.OK).fails(command), 0, 0},
		{"an edit that failed", begin().fails(command).fails(command).call("Edit", agentlog.Failed).fails(command), 3, 2},
		{"a command that can change files", begin().fails(command).fails(command).runs("npm install", false).fails(command), 0, 0},
		{"a command that failed after it changed a file", begin().fails(command).fails(command).fails("sed -i s/a/b/ a.js && npm test").fails(command), 0, 0},
		{"a linter that can repair", begin().fails(command).fails(command).
			command(&agentlog.Command{Text: "eslint --fix .", CheckTool: "eslint", CheckVerdict: "passed"}, agentlog.OK, time.Second).fails(command), 0, 0},
		{"an edit that was refused", begin().fails(command).fails(command).call("Edit", agentlog.Denied).fails(command), 3, 2},
		{"a patch without a result", begin().fails(command).fails(command).call("apply_patch", agentlog.NoResult).fails(command), 0, 0},
		{"a tool that nobody knows", begin().fails(command).fails(command).call("write_stdin", agentlog.OK).fails(command), 0, 0},
		{"a tool of an MCP server", begin().fails(command).fails(command).call("mcp__files__write", agentlog.OK).fails(command), 0, 0},
		{"a success between", begin().fails(command).fails(command).runs(command, false).fails(command), 0, 0},
		{"a new prompt between", begin().fails(command).fails(command).prompt("Again").answer(1).fails(command), 0, 0},
		{"three after an edit", begin().fails(command).call("Write", agentlog.OK).fails(command).fails(command).fails(command), 3, 4},
		{"the longer row of two", begin().fails("a").fails("a").fails("a").fails(command).fails(command).fails(command).fails(command), 4, 5},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := openTestDB(t)
			store(t, db, mainFile("a"), &tt.h.Batch)
			_, again := problemsOf(t, db, "a")
			if tt.times == 0 {
				assert.Nil(t, again)
				return
			}
			require.NotNil(t, again)
			assert.Equal(t, tt.times, again.Count)
			assert.Equal(t, command, again.Label)
			assert.Equal(t, tt.seq, again.Step.Seq)
		})
	}
}

// The failures of the session that this one continues are those of the other one.
func TestSession_FailedAgainWithCopies(t *testing.T) {
	db := openTestDB(t)
	first := newHistory("/home/dev/shop", start).prompt("Start it").answer(1).fails("npm start").fails("npm start").answer(1)
	store(t, db, mainFile("a"), &first.Batch)
	second := newHistory("/home/dev/shop", start).prompt("Start it").answer(1).fails("npm start").fails("npm start").answer(1).
		answer(1).fails("npm start").fails("npm start")
	store(t, db, mainFile("b"), &second.Batch)
	_, again := problemsOf(t, db, "b")
	assert.Nil(t, again, "only two are its own")

	second.answer(1).fails("npm start")
	store(t, db, mainFile("b"), &second.Batch)
	_, again = problemsOf(t, db, "b")
	require.NotNil(t, again)
	assert.Equal(t, 3, again.Count)
	assert.Equal(t, int64(6), again.Step.Seq, "the first of its own")
}

// A file from before this version gets both problems with the first look, and keeps them when
// the text of the commands is gone and the totals are computed again.
func TestReadOnce_ComputesTheTotalsAgain(t *testing.T) {
	ctx, path := context.Background(), filepath.Join(t.TempDir(), "coding.db")
	db, err := Open(ctx, path)
	require.NoError(t, err)
	keepText(t, db)
	h := newHistory("/home/dev/shop", start).prompt("Start it").answer(1).fails("npm start").fails("npm start").fails("npm start").check("failed").
		command(&agentlog.Command{Text: "sleep 100"}, agentlog.Interrupted, time.Second)
	store(t, db, mainFile("a"), &h.Batch)

	reopen := func(change string) {
		t.Helper()
		require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec(change)
			return err
		}))
		require.NoError(t, db.Close())
		db, err = Open(ctx, path)
		require.NoError(t, err)
		_, err = db.ReadOnce(ctx)
		require.NoError(t, err)
	}
	check := func() {
		t.Helper()
		failing, again := problemsOf(t, db, "a")
		require.NotNil(t, failing)
		require.NotNil(t, again)
		assert.Equal(t, 3, again.Count)
	}
	reopen(`UPDATE settings SET totals_version = 0;
		UPDATE sessions SET failed_check_source = NULL, failed_check_seq = NULL, failed_again = 0, failed_again_source = NULL, failed_again_seq = NULL;`)
	check()
	reopen(`UPDATE settings SET totals_version = 0; UPDATE commands SET command = NULL, program = NULL, subcommand = NULL, normalized = NULL;`)
	check()
	require.NoError(t, db.Close())
}
