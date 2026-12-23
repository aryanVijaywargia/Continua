package coding

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	codingschema "github.com/continua-ai/continua/db/schema/coding"
	"github.com/continua-ai/continua/internal/agentlog"
)

func toolsOf(t *testing.T, db *DB, filter *Filter) (tools []ToolUse, commands []CommandUse) {
	t.Helper()
	tools, commands, err := db.Tools(context.Background(), filter, 20)
	require.NoError(t, err)
	return tools, commands
}

// ranAs says how often each of the commands that failed ran and failed.
func ranAs(commands []CommandUse) map[string]string {
	ran := map[string]string{}
	for i := range commands {
		ran[commands[i].Name] = fmt.Sprintf("%d of %d", commands[i].Failed, commands[i].Runs)
	}
	return ran
}

func TestTools(t *testing.T) {
	db := openTestDB(t)
	one := newHistory("/home/dev/shop", start).prompt("a").answer(1)
	took := func(h *history, name string, took time.Duration, mark agentlog.Mark) {
		h.step(agentlog.Tool, name, took, func(step *agentlog.Step) { step.Mark = mark })
	}
	took(one, "Read", 10*time.Millisecond, agentlog.OK)
	took(one, "Read", 30*time.Millisecond, agentlog.Failed)
	took(one, "Read", time.Hour, agentlog.Interrupted)
	took(one, "WebFetch", time.Second, agentlog.Interrupted)
	one.call("mcp__tracker__get_issue", agentlog.OK).call("mcp__tracker__get_issue", agentlog.Failed)
	one.step(agentlog.Tool, "Skill", time.Second, func(step *agentlog.Step) { step.Skill = "deploy" })
	// The agent reads the file of a skill itself: a use of the skill, and a call of the tool.
	one.step(agentlog.Tool, "Read", 20*time.Millisecond, func(step *agentlog.Step) { step.Skill = "review" })
	two := newHistory("/home/dev/site", start.AddDate(0, 0, 1)).prompt("b").answer(1)
	took(two, "shell", time.Second, agentlog.OK)
	took(two, "Read", 50*time.Millisecond, agentlog.OK)
	store(t, db, mainFile("one"), &one.Batch)
	store(t, db, codexFile("two"), &two.Batch)

	tools, commands := toolsOf(t, db, &Filter{})
	assert.Equal(t, []ToolUse{
		{Name: "Read", Agents: []agentlog.Agent{agentlog.ClaudeCode, agentlog.Codex}, Calls: 5, Failed: 1, Median: ptr(25 * time.Millisecond)},
		{Name: "WebFetch", Agents: []agentlog.Agent{agentlog.ClaudeCode}, Calls: 1},
		{Name: "shell", Agents: []agentlog.Agent{agentlog.Codex}, Calls: 1, Median: ptr(time.Second)},
	}, tools)
	assert.Empty(t, commands)

	tools, _ = toolsOf(t, db, &Filter{From: start.Add(3 * time.Hour)})
	assert.Equal(t, []ToolUse{
		{Name: "Read", Agents: []agentlog.Agent{agentlog.Codex}, Calls: 1, Median: ptr(50 * time.Millisecond)},
		{Name: "shell", Agents: []agentlog.Agent{agentlog.Codex}, Calls: 1, Median: ptr(time.Second)},
	}, tools, "only the day")
	tools, _ = toolsOf(t, db, &Filter{Agents: []agentlog.Agent{agentlog.ClaudeCode}})
	assert.Len(t, tools, 2)
	assertActivity(t, db)
}

func TestTools_Commands(t *testing.T) {
	db := openTestDB(t)
	exits := func(h *history, code int, text, output string) {
		command := sh(text, output, agentlog.Failed)
		command.ExitCode = &code
		h.command(command, agentlog.Failed, time.Second)
	}
	h := day(3, "a").
		// The check failed each time, also when a pipe hid it.
		sh("go test ./cart | tail", failOutput, agentlog.OK).sh("go test ./cart", failOutput, agentlog.Failed).sh("go test ./cart", passOutput, agentlog.OK).
		sh("git push origin main", "rejected", agentlog.Failed).sh("git push", "done", agentlog.OK).sh("git status", "clean", agentlog.OK).
		sh("./deploy.sh now", "./deploy.sh: Permission denied", agentlog.Failed).
		sh("make release", "wait", agentlog.Interrupted).sh("make release", "no", agentlog.Failed).
		sh("npm install", "asked", agentlog.Denied).sh("npm install", "a hook", agentlog.HookBlocked)
	// A search without a match and a comparison with a difference are answers.
	for _, answer := range []string{"grep x a.go", "rg x", "git grep x", "git diff --exit-code", "diff a b", "test -f a", "npm ls | grep react"} {
		exits(h, 1, answer, "")
	}
	exits(h, 2, "grep '(' a.go", "Unmatched (")
	exits(h, 1, "node build.js", "TypeError")
	// Another command of the line failed, and not the check.
	h.sh("go vet ./cart && git push origin main", "rejected", agentlog.Failed).
		sh("pytest && ./run.sh", "== 3 passed in 0.10s ==\nno such host", agentlog.Failed).
		// The words of a refusal in the output of a test are no refusal.
		sh("go vet ./api", "vet: ./a.go:1:1: got 403 Forbidden: permission denied", agentlog.Failed).
		// Such a script is no check of its own, and has one name whether it fails or not.
		sh("npm run build", "built", agentlog.OK).sh("npm run build", "npm error code ELIFECYCLE\nnpm error Lifecycle script `build` failed with error:", agentlog.Failed)
	store(t, db, mainFile("a"), &h.Batch)

	_, commands := toolsOf(t, db, &Filter{})
	ran := ranAs(commands)
	assert.Equal(t, "2 of 3", ran["go test"])
	assert.Equal(t, "1 of 2", ran["git push"])
	assert.Equal(t, "1 of 1", ran["make release"], "the agent or a person stopped one")
	assert.Equal(t, "1 of 2", ran["go vet"])
	assert.Equal(t, "1 of 2", ran["npm run build"])
	assert.Equal(t, "1 of 2", ran["grep"], "only the pattern that is wrong")
	assert.Equal(t, "1 of 1", ran["node build.js"], "one that is no search")
	for _, name := range []string{"git status", "rg", "git grep", "git diff", "diff", "test", "npm ls", "pytest", "package script", "npm install", "./deploy.sh now", "deploy.sh", "./deploy.sh"} {
		assert.NotContains(t, ran, name)
	}
	assert.Equal(t, "go test", commands[0].Name, "the one that failed most is first")
	proof := commands[0].LastFailed
	assert.Equal(t, []any{"a", int64(3), ""}, []any{proof.Step.SessionID, proof.Step.Seq, proof.Step.SubagentID})
	assert.Equal(t, h.Steps[2].Start, proof.At)

	_, first, err := db.Tools(context.Background(), &Filter{}, 1)
	require.NoError(t, err)
	assert.Equal(t, commands[:1], first)
	assertActivity(t, db)
}

// A line with several commands is a run of its main one, and a failure of that one only when it failed.
func TestTools_OtherCommandsOfTheLine(t *testing.T) {
	db := openTestDB(t)
	h := day(3, "a").
		sh("cat a.txt; ls b", "ls: b: No such file or directory", agentlog.Failed).sh("cat a.txt", "cat: a.txt: No such file or directory", agentlog.Failed).
		sh("mkdir out && cp a out", "", agentlog.Failed).sh("pwd && ls b", "ls: b: No such file or directory", agentlog.Failed).
		sh("cd api && python3 load.py", "ValueError", agentlog.Failed).sh("python3 load.py; cat out.txt", "", agentlog.Failed).
		sh("env A=1 /go/toolchain@v0.0.1-go1.26.0/bin/go test ./cart", failOutput, agentlog.Failed).
		sh("H=/opt/bin/herder; $H list", "no", agentlog.Failed).sh("$H list", "no", agentlog.Failed).
		sh("python3 $SCRIPT", "no", agentlog.Failed)
	store(t, db, mainFile("a"), &h.Batch)

	_, commands := toolsOf(t, db, &Filter{})
	assert.Equal(t, map[string]string{
		"cat": "1 of 2", "python3 load.py": "1 of 2", "go test": "1 of 1", "herder": "1 of 1", "python3": "1 of 1",
	}, ranAs(commands))
	assertActivity(t, db)
}

// What an older version stored of a file that is gone cannot be read again. A line with one command says
// enough.
func TestTools_CommandsOfOlderVersions(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	h := day(3, "a").sh("git push", "no", agentlog.Failed).sh("git push && ls", "no", agentlog.Failed).sh("cat a\nls b", "no", agentlog.Failed).
		sh("npm ci", "ok", agentlog.OK).sh("cat $(ls a)", "no", agentlog.Failed).
		sh("! deploy now", "ok", agentlog.Failed)
	store(t, db, mainFile("a"), &h.Batch)
	migration, err := fs.ReadFile(codingschema.Migrations, "0019_main_failed.sql")
	require.NoError(t, err)
	_, update, found := strings.Cut(string(migration), "\n\n")
	require.True(t, found)
	require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE commands SET main_failed = 0; UPDATE settings SET totals_version = 4;" + update)
		return err
	}))
	require.NoError(t, db.updateTotals(ctx))
	_, commands := toolsOf(t, db, &Filter{})
	assert.Equal(t, map[string]string{"git push": "1 of 2"}, ranAs(commands))
}

// The last failure can be in a subagent, and the numbers of all sessions add up.
func TestTools_CommandsOfSubagents(t *testing.T) {
	db := openTestDB(t)
	store(t, db, mainFile("a"), &day(5, "a").sh("git push", "no", agentlog.Failed).Batch)
	store(t, db, subagentFile("a"), &day(2, "b").sh("git push", "no", agentlog.Failed).Batch)
	store(t, db, mainFile("c"), &day(3, "c").sh("git push", "yes", agentlog.OK).Batch)

	_, commands := toolsOf(t, db, &Filter{})
	require.Len(t, commands, 1)
	assert.Equal(t, map[string]string{"git push": "2 of 3"}, ranAs(commands))
	assert.Equal(t, []string{"a", "sub"}, []string{commands[0].LastFailed.Step.SessionID, commands[0].LastFailed.Step.SubagentID})

	_, commands = toolsOf(t, db, &Filter{To: time.Now().AddDate(0, 0, -4)})
	require.Len(t, commands, 1)
	assert.Equal(t, map[string]string{"git push": "1 of 1"}, ranAs(commands))
	assert.Empty(t, commands[0].LastFailed.Step.SubagentID)
}

// A session that goes on from another one has its steps again. They count once.
func TestTools_Inherited(t *testing.T) {
	db := openTestDB(t)
	first, second := batchOf(1, turn{"t1", 0}), batchOf(1, turn{"t1", 0}, turn{"t2", 60})
	for _, batch := range []*agentlog.Batch{first, second} {
		for i := range batch.Commands {
			batch.Commands[i].CheckVerdict = "failed"
		}
	}
	store(t, db, mainFile("a"), first)
	store(t, db, mainFile("b"), second)
	tools, commands := toolsOf(t, db, &Filter{})
	require.Len(t, tools, 1)
	assert.Equal(t, int64(2), tools[0].Calls)
	assert.Equal(t, map[string]string{"go test": "2 of 2"}, ranAs(commands))
	assertActivity(t, db)

	// The steps count in the other session once the first one is gone.
	require.NoError(t, db.DeleteSession(context.Background(), "a"))
	tools, _ = toolsOf(t, db, &Filter{})
	require.Len(t, tools, 1)
	assert.Equal(t, int64(2), tools[0].Calls)
	assertActivity(t, db)
}

// The name of a command is private text, that of a check is not.
func TestTools_HiddenText(t *testing.T) {
	ctx := context.Background()
	history := func() *agentlog.Batch {
		return &day(40, "a").sh("canary push", "no", agentlog.Failed).sh("go test ./cart", failOutput, agentlog.Failed).sh("go test ./cart", "", agentlog.Interrupted).Batch
	}
	check := map[string]string{"go test": "1 of 1"}
	for name, change := range map[string]SettingsChange{"hidden": {HideText: ptr(true)}, "too old": {KeepTextDays: ptr(30)}} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "coding.db")
			s := NewService(path)
			require.NoError(t, s.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{}))
			store(t, s.db, mainFile("a"), history())
			_, commands := toolsOf(t, s.db, &Filter{})
			require.Equal(t, map[string]string{"canary": "1 of 1", "go test": "1 of 1"}, ranAs(commands))

			require.NoError(t, s.ChangeSettings(ctx, change))
			require.NoError(t, s.db.ExpireText(ctx))
			_, commands = toolsOf(t, s.db, &Filter{})
			assert.Equal(t, check, ranAs(commands))
			assert.Empty(t, filesWith(t, path, "canary"))
			tools, _ := toolsOf(t, s.db, &Filter{})
			require.Len(t, tools, 1)
			assert.Equal(t, int64(3), tools[0].Calls, "the numbers stay")

			// The same for what a reader finds later.
			store(t, s.db, mainFile("b"), history())
			_, commands = toolsOf(t, s.db, &Filter{})
			assert.NotContains(t, ranAs(commands), "canary")
			require.NoError(t, s.Close())
		})
	}
}

// What an extension was used for over time adds up to its uses, and the sessions that the list
// picks are those that used it.
func TestExtensions_OverTime(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	one := newHistory("/home/dev/shop", start).prompt("a").answer(1).
		call("mcp__tracker__get_issue", agentlog.OK).call("mcp__tracker__get_issue", agentlog.Failed).after(20*time.Minute).
		call("mcp__tracker__add_note", agentlog.OK)
	one.Listed = []agentlog.Extension{{Kind: agentlog.MCPServer, Name: "tracker"}, {Kind: agentlog.Skill, Name: "tracker"}, {Kind: agentlog.Skill, Name: "deploy"}}
	two := newHistory("/home/dev/site", start.AddDate(0, 0, 1)).prompt("b").answer(1).call("mcp__tracker__get_issue", agentlog.OK)
	two.step(agentlog.Tool, "Skill", time.Second, func(step *agentlog.Step) { step.Skill = "deploy" })
	three := newHistory("/home/dev/site", start.AddDate(0, 0, 2)).prompt("c").answer(1)
	// The history of this one says only that the skill is in use, and not how often.
	three.Invoked = []agentlog.Invoked{{Skill: "review", At: three.at}}
	storeAll(t, db, one, two, three)
	for name, filter := range map[string]*Filter{
		"all": {}, "first day": {To: start.AddDate(0, 0, 1)}, "second day": {From: start.Add(time.Hour), To: start.AddDate(0, 0, 2)},
		"one project": {Projects: []string{NoProject}},
	} {
		extensions, _, err := db.Extensions(ctx, filter)
		require.NoError(t, err)
		for i := range extensions {
			e := &extensions[i]
			sum := int64(0)
			for _, uses := range e.OverTime {
				sum += uses.Uses
				assert.Zero(t, uses.At.Sub(start)%QuarterLength)
			}
			assert.Equal(t, e.Uses, sum, "%s %s", name, e.Name)
			page, err := db.Sessions(ctx, &SessionQuery{Filter: *filter, ExtensionKind: e.Kind, Extension: e.Name, Limit: 10})
			require.NoError(t, err)
			assert.Equal(t, e.UsedSessions, page.Total, "%s %s", name, e.Name)
		}
		if name != "all" {
			continue
		}
		require.NotEmpty(t, extensions)
		tracker := extensions[0]
		assert.Equal(t, []any{"tracker", int64(4), int64(1)}, []any{tracker.Name, tracker.Uses, tracker.Failed})
		assert.Equal(t, []UsesAt{{start, 2}, {start.Add(15 * time.Minute), 1}, {start.AddDate(0, 0, 1), 1}}, tracker.OverTime)
	}
	extensions, _, err := db.Extensions(ctx, &Filter{From: start.AddDate(0, 0, 2)})
	require.NoError(t, err)
	require.NotEmpty(t, extensions)
	assert.Equal(t, "review", extensions[0].Name)
	assert.Equal(t, []UsesAt{{start.AddDate(0, 0, 2), 1}}, extensions[0].OverTime)
}

// An older Continua that has the file open does not know the table, and hides the text too.
func TestTools_HiddenByAnOlderVersion(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	store(t, db, mainFile("a"), &day(1, "a").sh("canary", "no", agentlog.Failed).after(time.Hour).sh("canary", "no", agentlog.Failed).Batch)
	require.Len(t, quarterRows(t, db, "command_uses"), 2)
	require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error { return db.writeQ.WithTx(tx).HideCommands(ctx) }))
	assert.Empty(t, quarterRows(t, db, "command_uses"))
}

// Most of what the history says about a command can be missing, and SQL then answers neither yes nor no.
// Each command has a quarter of an hour of its own, because a sum leaves out what is missing.
func TestTools_CommandsWithMissingValues(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	store(t, db, mainFile("a"), &newHistory("/home/dev/shop", start).prompt("a").answer(1).sh("git", "", agentlog.Failed).Batch)
	require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`
			CREATE TEMP TABLE every AS
			WITH programs (program) AS (VALUES (NULL), ('git'), ('grep'), ('ls')),
				subcommands (subcommand) AS (VALUES (NULL), ('diff'), ('push')),
				marks (mark) AS (VALUES (NULL), ('ok'), ('error'), ('denied'), ('interrupted')),
				classes (error_class) AS (VALUES (NULL), ('no_match'), ('permission'), ('timeout')),
				exits (exit_code) AS (VALUES (NULL), (0), (1), (2)),
				checks (check_tool, check_verdict) AS (VALUES (NULL, NULL), ('go test', 'failed'), ('go test', 'unknown'), ('make', 'failed'), ('make', 'passed')),
				mains (main_failed) AS (VALUES (0), (1))
			SELECT row_number() OVER () + 1000 AS n, * FROM programs, subcommands, marks, classes, exits, checks, mains;
			INSERT INTO steps (source, seq, request, source_id, kind, name, message, started_at, ended_at, mark, is_command,
					input_tokens, cache_write_tokens, cache_read_tokens, output_tokens)
				SELECT steps.source, n, 1, 'call-' || n, 'TOOL', 'Bash', steps.message, steps.started_at + n * 900000000,
					iif(n % 2, NULL, steps.started_at + n * 900000000 + 1000), every.mark, 1, 0, 0, 0, 0
				FROM every, steps WHERE steps.is_command = 1;
			INSERT INTO commands (source, seq, program, subcommand, reads_only, exit_code, error_class, check_tool, check_verdict, feeds_pipe, check_version, main_failed)
				SELECT commands.source, n, every.program, every.subcommand, 0, every.exit_code, every.error_class, every.check_tool, every.check_verdict, 0, 1, every.main_failed
				FROM every, commands;`)
		if err != nil {
			return err
		}
		return (&Update{ctx: ctx, q: db.writeQ.WithTx(tx)}).setActivity(1)
	}))
	assert.Greater(t, len(quarterRows(t, db, "command_uses")), 1000)
	assertActivity(t, db)

	// A git command without a subcommand, whose exit code is 1, failed.
	var failed int
	require.NoError(t, db.file.ReadDB().QueryRow(`SELECT count(*) FROM command_uses WHERE name = 'git' AND failed = 1`).Scan(&failed))
	assert.Positive(t, failed)
}

// Cursor does not say how a call ended, so its calls can't be counted as calls that went well.
func TestTools_AgentsWithoutResults(t *testing.T) {
	db := openTestDB(t)
	claude := newHistory("/home/dev/shop", start).prompt("a").answer(1).call("Read", agentlog.Failed)
	cursor := newHistory("/home/dev/shop", start.AddDate(0, 0, 1)).prompt("a").answer(1).call("Read", "").call("Read", "").call("Write", "")
	source := mainFile("two")
	source.Agent = agentlog.Cursor
	store(t, db, mainFile("one"), &claude.Batch)
	store(t, db, source, &cursor.Batch)

	tools, _ := toolsOf(t, db, &Filter{})
	require.Len(t, tools, 2)
	for i, want := range []ToolUse{{Name: "Read", Calls: 3, Failed: 1, WithoutResult: 2}, {Name: "Write", Calls: 1, WithoutResult: 1}} {
		got := tools[i]
		assert.Equal(t, want, ToolUse{Name: got.Name, Calls: got.Calls, Failed: got.Failed, WithoutResult: got.WithoutResult})
	}
}
