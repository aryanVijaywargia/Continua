package coding

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	codingschema "github.com/continua-ai/continua/db/schema/coding"
	"github.com/continua-ai/continua/internal/agentlog"
)

// quarterRows returns a table with a row for each quarter, a line for each row.
func quarterRows(t *testing.T, db *DB, table string) (lines []string) {
	t.Helper()
	columns, err := db.columns(context.Background(), table)
	require.NoError(t, err)
	rows, err := db.file.ReadDB().Query("SELECT * FROM " + table + " ORDER BY 1, 2, 3, 4")
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		values := make([]any, len(columns))
		for i := range values {
			values[i] = new(any)
		}
		require.NoError(t, rows.Scan(values...))
		line := ""
		for i := range values {
			line += fmt.Sprint(columns[i], "=", *values[i].(*any), " ")
		}
		lines = append(lines, line)
	}
	require.NoError(t, rows.Err())
	return lines
}

// assertActivity checks that the rows add up to the totals of each session, and that a file from
// before the table gets the same ones.
func assertActivity(t *testing.T, db *DB) {
	t.Helper()
	var wrong int
	require.NoError(t, db.file.ReadDB().QueryRow(`SELECT count(*) FROM sessions LEFT JOIN (
			SELECT session, sum(input_tokens) AS input, sum(cache_write_tokens) AS written, sum(cache_read_tokens) AS read,
				sum(output_tokens) AS output, sum(cost_nanos) AS cost, sum(unpriced_answers) AS unpriced
			FROM activity GROUP BY session) AS sums ON sums.session = sessions.id
		WHERE (coalesce(input, 0), coalesce(written, 0), coalesce(read, 0), coalesce(output, 0), coalesce(cost, 0), coalesce(unpriced, 0))
			IS NOT (sessions.input_tokens, sessions.cache_write_tokens, sessions.cache_read_tokens, sessions.output_tokens,
				coalesce(sessions.cost_nanos, 0), sessions.unpriced_answers)`).Scan(&wrong))
	assert.Zero(t, wrong, "sessions whose rows are not their totals")

	for name, tables := range map[string][]string{"0012_activity.sql": {"activity"}, "0017_tool_uses.sql": {"tool_uses", "command_uses"}} {
		kept := map[string][]string{}
		migration, err := fs.ReadFile(codingschema.Migrations, name)
		require.NoError(t, err)
		again := "DROP TRIGGER IF EXISTS hide_command_uses;\n" + string(migration)
		for _, table := range tables {
			kept[table] = quarterRows(t, db, table)
			again = "DROP TABLE " + table + ";\n" + again
		}
		require.NoError(t, db.file.WithSQLTx(context.Background(), func(tx *sql.Tx) error {
			_, err := tx.Exec(again)
			return err
		}))
		for _, table := range tables {
			if table != "command_uses" { // Which command of a line failed is newer than that migration.
				assert.Equal(t, kept[table], quarterRows(t, db, table), "%s, the same as after an update", table)
			}
		}
		require.NoError(t, db.file.WithSQLTx(context.Background(), func(tx *sql.Tx) error {
			update := &Update{ctx: context.Background(), q: db.writeQ.WithTx(tx)}
			sessions, err := update.q.ListSessionIDs(update.ctx)
			for _, session := range sessions {
				err = errors.Join(err, update.setActivity(session))
			}
			return err
		}))
		for _, table := range tables {
			assert.Equal(t, kept[table], quarterRows(t, db, table), "%s, the same again", table)
		}
	}
}

func TestNoModel(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	h := newHistory("/home/dev/shop", start).prompt("a").step(agentlog.Answer, noModel, time.Minute, nil).answer(2)
	store(t, db, mainFile("main"), &h.Batch)

	quarters, err := db.Quarters(ctx, &Filter{})
	require.NoError(t, err)
	for i := range quarters {
		assert.NotEqual(t, noModel, quarters[i].Model)
	}
	uses, err := db.FirstUses(ctx, &Filter{})
	require.NoError(t, err)
	assert.Equal(t, []string{"model"}, slices.Collect(maps.Keys(uses)))
	activity, err := db.Activity(ctx, &Filter{})
	require.NoError(t, err)
	for i := range activity.Slots {
		assert.NotEqual(t, noModel, activity.Slots[i].Model)
	}
	page, err := db.Sessions(ctx, &SessionQuery{Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, []string{"model"}, page.Sessions[0].Models)
	steps, err := db.Steps(ctx, &StepQuery{SessionID: "main", Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, steps.Steps[0].Name, "the step stays, without a model")
}

func TestQuarters(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	at := start.Add(10 * time.Minute)
	h := newHistory("/home/dev/shop", at).prompt("a").
		step(agentlog.Answer, "claude-opus-5-6", 10*time.Minute, func(step *agentlog.Step) { step.Tokens.Output = 100 }).
		step(agentlog.Tool, "Read", 20*time.Minute, nil).
		answer(7).answer(8)
	store(t, db, mainFile("busy"), &h.Batch)
	store(t, db, mainFile("asked"), &newHistory("/home/dev/blog", at).prompt("b").Batch)

	quarters, err := db.Quarters(ctx, &Filter{})
	require.NoError(t, err)
	type row struct {
		session, model string
		at             time.Time
		output         int64
	}
	rows := func(quarters []Quarter) (rows []row) {
		for _, q := range quarters {
			rows = append(rows, row{q.Session.ID, q.Model, q.At, q.Tokens.Output})
		}
		return rows
	}
	assert.ElementsMatch(t, []row{
		{"busy", "claude-opus-5-6", start, 100},
		{"busy", "", start.Add(15 * time.Minute), 0},
		{"busy", "", start, 0},
		{"busy", "model", start.Add(30 * time.Minute), 15},
		{"asked", "", start, 0},
	}, rows(quarters), "also a session with only a prompt")

	late, err := db.Quarters(ctx, &Filter{From: start.Add(31 * time.Minute)})
	require.NoError(t, err)
	assert.Equal(t, []row{{"busy", "model", start.Add(30 * time.Minute), 15}}, rows(late), "the quarter in which the period starts is in it")
	assert.Equal(t, int64(2), late[0].Spent.Unpriced)
	early, err := db.Quarters(ctx, &Filter{To: start.Add(30 * time.Minute)})
	require.NoError(t, err)
	assert.Len(t, early, 4, "the one in which it ends is not")

	for _, filter := range []Filter{{Agents: []agentlog.Agent{agentlog.Codex}}, {Machines: []string{"other"}}, {Projects: []string{NoProject}}} {
		none, err := db.Quarters(ctx, &filter)
		require.NoError(t, err)
		assert.Empty(t, none, filter)
	}

	uses, err := db.FirstUses(ctx, &Filter{From: time.Now()})
	require.NoError(t, err)
	assert.Equal(t, map[string]time.Time{"claude-opus-5-6": at, "model": at.Add(30 * time.Minute)}, uses, "whatever the period is")

	for name, query := range map[string]*SessionQuery{
		"used":            {Model: "model"},
		"not in this day": {Model: "model", Filter: Filter{From: start.AddDate(0, 0, 1)}},
		"nowhere":         {Model: "claude-haiku-5-5"},
	} {
		query.Limit = 10
		page, err := db.Sessions(ctx, query)
		require.NoError(t, err)
		assert.Equal(t, name == "used", len(page.Sessions) == 1, name)
	}

	assertActivity(t, db)
	require.NoError(t, db.DeleteSession(ctx, "busy"))
	assert.Len(t, quarterRows(t, db, "activity"), 1)
	assert.Empty(t, quarterRows(t, db, "tool_uses"))
}
