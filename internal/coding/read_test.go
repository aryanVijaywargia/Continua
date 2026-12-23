package coding

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// history builds the batch of one file step by step.
type history struct {
	agentlog.Batch
	at      time.Time
	message string
}

func newHistory(folder string, at time.Time) *history {
	return &history{Batch: agentlog.Batch{Folder: folder, Version: "1.0.0", Versions: []string{"1.0.0"}}, at: at}
}

func (h *history) prompt(text string) *history {
	number := len(h.Requests) + 1
	key := fmt.Sprintf("%s-prompt-%d", h.at, number)
	h.Requests = append(h.Requests, agentlog.Request{
		Number: number, RecordID: key, CopyKey: key, Typed: true, Start: h.at, End: h.at, FirstSeq: int64(len(h.Steps) + 1),
	})
	h.Texts = append(h.Texts, agentlog.Text{Role: agentlog.Prompt, N: int64(number), At: h.at, Text: text})
	return h
}

// step adds a step that takes this long, and lets the caller change it.
func (h *history) step(kind agentlog.Kind, name string, took time.Duration, change func(*agentlog.Step)) *history {
	seq := int64(len(h.Steps) + 1)
	id := fmt.Sprintf("%s-%d", h.at, seq)
	if kind != agentlog.Tool {
		h.message = id
	}
	step := agentlog.Step{
		Seq: seq, Request: len(h.Requests), SourceID: id, Kind: kind, Name: name, Message: h.message, Start: h.at, End: h.at.Add(took),
	}
	if kind == agentlog.Tool {
		step.Mark = agentlog.OK
	}
	if change != nil {
		change(&step)
	}
	h.Steps = append(h.Steps, step)
	h.at = h.at.Add(took)
	if len(h.Requests) > 0 {
		h.Requests[len(h.Requests)-1].End = h.at
	}
	return h
}

func (h *history) answer(output int64) *history {
	return h.step(agentlog.Answer, "model", time.Second, func(step *agentlog.Step) { step.Tokens.Output = output })
}

func (h *history) command(command *agentlog.Command, mark agentlog.Mark, took time.Duration) *history {
	h.step(agentlog.Tool, "Bash", took, func(step *agentlog.Step) { step.Command, step.Mark = true, mark })
	command.Seq = int64(len(h.Steps))
	h.Commands = append(h.Commands, *command)
	h.Texts = append(h.Texts,
		agentlog.Text{Role: agentlog.StepTitle, N: command.Seq, At: h.at, Text: command.Text},
		agentlog.Text{Role: agentlog.Input, N: command.Seq, At: h.at, Text: command.Text},
		agentlog.Text{Role: agentlog.Output, N: command.Seq, At: h.at, Text: "output of " + command.Text})
	return h
}

func failedCheck() *agentlog.Command {
	return &agentlog.Command{
		Text: "go test ./... | tail", CheckTool: "go test", CheckVerdict: "failed",
		Evidence: "--- FAIL: TestCart", FeedsPipe: true,
	}
}

func kindsOf(facts []Fact) (kinds []FactKind) {
	for _, fact := range facts {
		kinds = append(kinds, fact.Kind)
	}
	return kinds
}

func idsOf(sessions []Session) (ids []string) {
	for i := range sessions {
		ids = append(ids, sessions[i].ID)
	}
	return ids
}

// storeWorkday stores a session with a problem of each kind and a tree of subagents, and a
// quiet one in another repository.
func storeWorkday(t *testing.T, db *DB) {
	t.Helper()
	busy := newHistory("/home/dev/shop", start).
		prompt("Fix the cart\nand its tests").answer(100).
		command(failedCheck(), agentlog.OK, time.Second).
		command(&agentlog.Command{Text: "sleep 400"}, agentlog.OK, 400*time.Second).
		step(agentlog.Tool, "Task", time.Minute, func(step *agentlog.Step) { step.SourceID = "call-1" }).
		prompt("Go on").answer(100).
		command(&agentlog.Command{Text: "make deploy"}, agentlog.Denied, 0).
		command(&agentlog.Command{Text: "make deploy"}, agentlog.HookBlocked, 0).
		command(&agentlog.Command{Text: "make deploy"}, agentlog.Denied, 0).
		command(&agentlog.Command{Text: "cat gone"}, agentlog.Failed, time.Second).
		step(agentlog.Compaction, "compaction", 0, nil)
	child := newHistory("/home/dev/shop", start.Add(2*time.Minute)).
		prompt("Look at the cart").answer(300).
		// An old version: only the result names the subagent.
		step(agentlog.Tool, "Task", time.Second, func(step *agentlog.Step) { step.StartedSubagent = "grandchild" })
	grandchild := newHistory("/home/dev/shop", start.Add(3*time.Minute)).
		prompt("Look at the tests").answer(200).command(failedCheck(), agentlog.OK, time.Second)

	store(t, db, mainFile("busy"), &busy.Batch)
	source := subagentFile("busy")
	source.Subagent = &agentlog.Subagent{ID: "child", Name: "Explore", Task: "look", StartedBy: "call-1"}
	store(t, db, source, &child.Batch)
	source = subagentFile("busy")
	source.Key += "2"
	source.Subagent = &agentlog.Subagent{ID: "grandchild", Name: "Explore"}
	store(t, db, source, &grandchild.Batch)

	quiet := newHistory("/home/dev/site", start.Add(time.Hour)).prompt("Say hello").answer(10)
	store(t, db, mainFile("quiet"), &quiet.Batch)
}

func TestSessions(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	storeWorkday(t, db)

	page, err := db.Sessions(ctx, &SessionQuery{Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"quiet", "busy"}, idsOf(page.Sessions))
	assert.Equal(t, 2, page.Total)
	assert.Equal(t, []FacetValue{{Value: string(agentlog.ClaudeCode), Count: 2}}, page.Agents)
	assert.Len(t, page.Repositories, 2)

	busy := page.Sessions[1]
	assert.Equal(t, "Fix the cart", busy.Title)
	assert.Equal(t, "shop", busy.Repository.Name)
	assert.Equal(t, []string{"1.0.0"}, busy.Versions)
	assert.Equal(t, []string{"model"}, busy.Models)
	assert.Equal(t, int64(700), busy.Tokens.Output)
	assert.Equal(t, int64(2), busy.Requests)
	assert.Equal(t, int64(2), busy.Subagents)
	assert.Equal(t, 400*time.Second, *busy.LongestCommand)
	require.Equal(t, []FactKind{EndedFailing, UnmarkedFailures, BlockedCalls, LongWait, SubagentOutput, Compacted}, kindsOf(busy.Facts))
	assert.Equal(t, "go test", busy.Facts[0].Label)
	assert.Equal(t, "grandchild", busy.Facts[0].Step.SubagentID, "the subagent ran the last check")
	assert.Equal(t, 2, busy.Facts[1].Count, "one of the main agent, one of a subagent")
	assert.Equal(t, 3, busy.Facts[2].Count)
	assert.Equal(t, "sleep 400", busy.Facts[3].Label)
	assert.Equal(t, int64(3), busy.Facts[3].Step.Seq)
	assert.InDelta(t, 5.0/7, busy.Facts[4].Share, 0.001)

	quiet := page.Sessions[0]
	assert.Empty(t, quiet.Facts)
	assert.Nil(t, quiet.LongestCommand)

	for _, tt := range []struct {
		name  string
		query SessionQuery
		want  []string
	}{
		{"fact", SessionQuery{Fact: LongWait}, []string{"busy"}},
		{"problem", SessionQuery{Problem: true}, []string{"busy"}},
		{"project", SessionQuery{Filter: Filter{Projects: []string{quiet.Repository.ID}}}, []string{"quiet"}},
		{"text of the title", SessionQuery{Text: "CART"}, []string{"busy"}},
		{"since", SessionQuery{Filter: Filter{From: start.Add(30 * time.Minute)}}, []string{"quiet"}},
		{"sort", SessionQuery{Sort: ByOutputTokens}, []string{"busy", "quiet"}},
		{"sort without a command", SessionQuery{Sort: ByLongestWait}, []string{"busy", "quiet"}},
		{"another agent", SessionQuery{Filter: Filter{Agents: []agentlog.Agent{agentlog.Codex}}}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tt.query.Limit = 10
			page, err := db.Sessions(ctx, &tt.query)
			require.NoError(t, err)
			assert.Equal(t, tt.want, idsOf(page.Sessions))
			assert.Equal(t, len(tt.want), page.Total)
		})
	}

	// A filter's own values are counted without it, and a page past the end is empty.
	page, err = db.Sessions(ctx, &SessionQuery{Filter: Filter{Projects: []string{quiet.Repository.ID}}, Limit: 1, Offset: 5})
	require.NoError(t, err)
	assert.Len(t, page.Repositories, 2)
	assert.Empty(t, page.Facts)
	assert.Empty(t, page.Sessions)
	assert.Equal(t, 1, page.Total)

	// A problem and a fact are one filter, so the choices beside the chosen one keep their numbers.
	page, err = db.Sessions(ctx, &SessionQuery{Fact: FailedAgain, Limit: 10})
	require.NoError(t, err)
	assert.Zero(t, page.Total)
	assert.Equal(t, 1, page.Problems)
	all, err := db.Sessions(ctx, &SessionQuery{})
	require.NoError(t, err)
	withProblem, err := db.Sessions(ctx, &SessionQuery{Problem: true})
	require.NoError(t, err)
	assert.Equal(t, all.Facts, withProblem.Facts)
	assert.Equal(t, 1, withProblem.Problems)
}

// The work of a subagent counts in the request that started it, through every parent.
func TestSession(t *testing.T) {
	db := openTestDB(t)
	storeWorkday(t, db)
	detail, err := db.Session(context.Background(), "busy")
	require.NoError(t, err)

	require.Len(t, detail.Requests, 2)
	first, second := detail.Requests[0], detail.Requests[1]
	assert.Equal(t, "Fix the cart\nand its tests", first.Prompt)
	assert.Equal(t, int64(600), first.Tokens.Output)
	assert.Equal(t, int64(4), first.Steps, "only those of the main agent")
	assert.Equal(t, []FactKind{EndedFailing, UnmarkedFailures, LongWait, SubagentOutput}, kindsOf(first.Facts))
	assert.Equal(t, 2, first.Facts[1].Count)
	assert.Equal(t, int64(100), second.Tokens.Output)
	assert.Equal(t, int64(5), *second.FirstSeq)
	assert.Equal(t, []FactKind{BlockedCalls, Compacted}, kindsOf(second.Facts))

	require.Len(t, detail.Subagents, 2)
	child, grandchild := detail.Subagents[0], detail.Subagents[1]
	assert.Equal(t, "child", child.ID)
	assert.Equal(t, "look", child.Task)
	assert.Equal(t, "", child.ParentStep.SubagentID)
	assert.Equal(t, int64(4), child.ParentStep.Seq)
	assert.Equal(t, int64(300), child.Tokens.Output)
	assert.Equal(t, "child", grandchild.ParentStep.SubagentID)
	assert.Equal(t, []FactKind{EndedFailing, UnmarkedFailures}, kindsOf(grandchild.Facts))

	problems := make([]string, 0, len(detail.Problems))
	for _, problem := range detail.Problems {
		problems = append(problems, fmt.Sprintf("%s %s%d", problem.Problem, problem.Step.SubagentID, problem.Step.Seq))
	}
	assert.Equal(t, []string{
		"unmarked_failure 2", "long_wait 3", "unmarked_failure grandchild2", "blocked 6", "blocked 7", "blocked 8", "error 9",
	}, problems)
	assert.Equal(t, 7, detail.ProblemTotal)

	_, err = db.Session(context.Background(), "gone")
	require.ErrorIs(t, err, ErrNotFound)
}

func (h *history) answerOf(model string, tokens agentlog.Tokens) *history {
	return h.step(agentlog.Answer, model, time.Second, func(step *agentlog.Step) { step.Tokens = tokens })
}

// The cost of a session has that of its subagents, and says when a model has no price. The
// costs follow the price list, also when the agent has deleted its files.
func TestSessions_Cost(t *testing.T) {
	path, ctx := filepath.Join(t.TempDir(), "coding.db"), context.Background()
	db, err := Open(ctx, path)
	require.NoError(t, err)
	const million = 1_000_000
	dear := newHistory("/home/dev/shop", start).prompt("Fix the cart").
		answerOf("claude-opus-5-6", agentlog.Tokens{CacheWrite: million}).
		answerOf("model", agentlog.Tokens{CacheRead: 1}).
		answerOf("<synthetic>", agentlog.Tokens{}).
		step(agentlog.Tool, "claude-opus-5-6", time.Second, nil)
	dear.Steps[0].Fast, dear.Steps[0].CacheWriteLong = true, million
	store(t, db, mainFile("dear"), &dear.Batch)
	source := subagentFile("dear")
	source.Subagent = &agentlog.Subagent{ID: "child", Name: "Explore"}
	store(t, db, source, &newHistory("/home/dev/shop", start.Add(time.Minute)).answerOf("claude-haiku-4-5", agentlog.Tokens{Input: million}).Batch)
	cheap := newHistory("/home/dev/shop", start.Add(2*time.Hour)).prompt("Say hello").answerOf("gpt-6.2-sol", agentlog.Tokens{Output: 10_000})
	store(t, db, mainFile("cheap"), &cheap.Batch)
	damaged := newHistory("/home/dev/shop", start.Add(-time.Hour)).prompt("Say hello").
		answerOf("gpt-6.2-sol", agentlog.Tokens{Output: 1000}).answerOf("gpt-6.2-sol", agentlog.Tokens{Input: -5})
	store(t, db, mainFile("damaged"), &damaged.Batch)
	unknown := newHistory("/home/dev/shop", start.Add(3*time.Hour)).prompt("Say hello").answer(9000)
	store(t, db, mainFile("unknown"), &unknown.Batch)

	check := func() {
		page, err := db.Sessions(ctx, &SessionQuery{Sort: ByCost, Limit: 10})
		require.NoError(t, err)
		require.Equal(t, []string{"dear", "cheap", "damaged", "unknown"}, idsOf(page.Sessions))
		assert.Equal(t, &Cost{Dollars: 17, Partial: true}, page.Sessions[0].Cost)
		assert.Equal(t, &Cost{Dollars: 0.1}, page.Sessions[1].Cost)
		assert.Equal(t, &Cost{Dollars: 0.01, Partial: true}, page.Sessions[2].Cost)
		assert.Nil(t, page.Sessions[3].Cost, "not a cost of 0")

		steps, err := db.Steps(ctx, &StepQuery{SessionID: "dear", Limit: 10})
		require.NoError(t, err)
		require.Len(t, steps.Steps, 4)
		assert.Equal(t, &Cost{Dollars: 16}, steps.Steps[0].Cost)
		for _, step := range steps.Steps[1:] {
			assert.Nil(t, step.Cost, step.Name)
		}
	}
	check()

	// The costs and the totals of another version, as after an update of Continua.
	before, err := db.Sessions(ctx, &SessionQuery{Limit: 1})
	require.NoError(t, err)
	for _, change := range []string{"price_version = 0", "totals_version = 1"} {
		require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.Exec(`UPDATE settings SET ` + change + `; UPDATE sessions SET cost_nanos = 1, unpriced_answers = 0, length_us = 1;`)
			if err == nil && change == "price_version = 0" {
				_, err = tx.Exec(`UPDATE steps SET cost_nanos = 1 WHERE kind = 'LLM'`)
			}
			return err
		}))
		require.NoError(t, db.Close())
		db, err = Open(ctx, path)
		require.NoError(t, err)
		_, err = db.ReadOnce(ctx)
		require.NoError(t, err)
		check()
		after, err := db.Sessions(ctx, &SessionQuery{Limit: 1})
		require.NoError(t, err)
		assert.Equal(t, before.Sessions[0].Length, after.Sessions[0].Length)
	}
	require.NoError(t, db.Close())
}

// An answer that a session has from an earlier one costs nothing there.
func TestSteps_CostOfACopy(t *testing.T) {
	db := openTestDB(t)
	first := newHistory("/home/dev/shop", start).prompt("Fix the cart").answerOf("claude-opus-5-6", agentlog.Tokens{Output: 50_000})
	store(t, db, mainFile("first"), &first.Batch)
	first.prompt("And the tests").answerOf("claude-opus-5-6", agentlog.Tokens{Output: 100_000})
	store(t, db, mainFile("second"), &first.Batch)

	steps, err := db.Steps(context.Background(), &StepQuery{SessionID: "second", Limit: 10})
	require.NoError(t, err)
	require.Len(t, steps.Steps, 2)
	assert.True(t, steps.Steps[0].Inherited)
	assert.Nil(t, steps.Steps[0].Cost)
	assert.Equal(t, &Cost{Dollars: 2}, steps.Steps[1].Cost)
}

func TestSteps(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	storeWorkday(t, db)
	page, err := db.Steps(ctx, &StepQuery{SessionID: "busy", Limit: 4})
	require.NoError(t, err)
	assert.Equal(t, int64(10), page.Total)
	assert.True(t, page.More)
	require.Len(t, page.Steps, 4)
	assert.Equal(t, &Check{Tool: "go test", Verdict: "failed", Evidence: "--- FAIL: TestCart", Unmarked: true, FeedsPipe: true}, page.Steps[1].Check)
	assert.Equal(t, UnmarkedFailure, page.Steps[1].Problem)
	assert.True(t, page.Steps[1].HasOutput)
	assert.False(t, page.Steps[0].HasInput)
	assert.Equal(t, "child", page.Steps[3].StartedSubagent)

	page, err = db.Steps(ctx, &StepQuery{SessionID: "busy", After: 4, Limit: 6})
	require.NoError(t, err)
	assert.False(t, page.More, "the last page is full")
	assert.Len(t, page.Steps, 6)
	request := page.Steps[0].RequestID

	page, err = db.Steps(ctx, &StepQuery{SessionID: "busy", RequestID: request, Problem: Blocked, Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, int64(3), page.Total)
	assert.True(t, page.More)

	page, err = db.Steps(ctx, &StepQuery{SessionID: "busy", SubagentID: "child", Limit: 10})
	require.NoError(t, err)
	require.Len(t, page.Steps, 2)
	assert.Equal(t, "child", page.Steps[0].Ref.SubagentID)
	assert.Equal(t, "grandchild", page.Steps[1].StartedSubagent)

	for _, query := range []StepQuery{
		{SessionID: "gone"}, {SessionID: "busy", SubagentID: "gone"}, {SessionID: "busy", RequestID: "x"},
		{SessionID: "quiet", RequestID: request},
	} {
		_, err = db.Steps(ctx, &query)
		require.ErrorIs(t, err, ErrNotFound, "%+v", query)
	}
}

func TestTexts(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	storeWorkday(t, db)
	page, err := db.Steps(ctx, &StepQuery{SessionID: "busy", Limit: 2})
	require.NoError(t, err)
	answer, command := page.Steps[0], page.Steps[1]

	input, output, err := db.StepText(ctx, command.Ref.ID)
	require.NoError(t, err)
	assert.Equal(t, "go test ./... | tail", input.Text)
	assert.Equal(t, "output of go test ./... | tail", output.Text)
	input, _, err = db.StepText(ctx, answer.Ref.ID)
	require.NoError(t, err)
	assert.Equal(t, Text{State: "none"}, input)
	prompt, err := db.RequestText(ctx, answer.RequestID)
	require.NoError(t, err)
	assert.Equal(t, "Fix the cart\nand its tests", prompt.Text)

	for _, id := range []string{"", "x", "1-", "-1", "1-999", "99-1"} {
		_, _, err = db.StepText(ctx, id)
		require.ErrorIs(t, err, ErrNotFound, id)
		_, err = db.RequestText(ctx, id)
		require.ErrorIs(t, err, ErrNotFound, id)
	}

	hide := true
	require.NoError(t, db.ChangeSettings(ctx, SettingsChange{HideText: &hide}))
	_, output, err = db.StepText(ctx, command.Ref.ID)
	require.NoError(t, err)
	assert.Equal(t, "hidden", output.State)
	assert.Empty(t, output.Text)
	detail, err := db.Session(ctx, "busy")
	require.NoError(t, err)
	assert.Empty(t, detail.Session.Title)
	assert.Regexp(t, "^repository-[0-9a-f]{6}$", detail.Session.Repository.Name)
	assert.Empty(t, detail.Requests[0].Prompt)
	assert.Empty(t, detail.Subagents[0].Task)
	assert.Empty(t, detail.Problems[0].Title)
	assert.Equal(t, 7, detail.ProblemTotal, "the numbers stay")
}

func TestExtensions(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	call := func(h *history, name, skill string) *history {
		return h.step(agentlog.Tool, name, time.Second, func(step *agentlog.Step) { step.Skill = skill })
	}
	one := newHistory("/home/dev/shop", start).prompt("a").answer(1)
	call(call(call(one, "mcp__tracker__get_issue", ""), "mcp__tracker__get_issue", ""), "mcp__tracker__add_note", "")
	call(one, "Skill", "deploy")
	one.Listed = []agentlog.Extension{{Kind: agentlog.Skill, Name: "deploy"}, {Kind: agentlog.Skill, Name: "review"}, {Kind: agentlog.MCPServer, Name: "tracker"}}
	two := newHistory("/home/dev/site", start.Add(time.Hour)).prompt("b").answer(1)
	call(two, "mcp__tracker__get_issue", "") // It lists nothing, but used it.
	store(t, db, mainFile("one"), &one.Batch)
	store(t, db, mainFile("two"), &two.Batch)

	extensions, sessions, err := db.Extensions(ctx, &Filter{})
	require.NoError(t, err)
	assert.Equal(t, 2, sessions)
	require.Len(t, extensions, 3)
	tracker, deploy, review := extensions[0], extensions[1], extensions[2]
	assert.Equal(t, []any{"tracker", 2, 2, int64(4)}, []any{tracker.Name, tracker.ListedSessions, tracker.UsedSessions, tracker.Uses})
	assert.Equal(t, []FacetValue{{Value: "get_issue", Count: 3}, {Value: "add_note", Count: 1}}, tracker.Tools)
	assert.Equal(t, []ExtensionUse{{Agent: agentlog.ClaudeCode, Model: "model", Uses: 4}}, tracker.UsedBy)
	assert.Equal(t, start.Add(time.Hour+time.Second), tracker.LastUsed)
	assert.Equal(t, []any{"deploy", 1, 1, int64(1)}, []any{deploy.Name, deploy.ListedSessions, deploy.UsedSessions, deploy.Uses})
	assert.Equal(t, []any{"review", 1, 0, int64(0)}, []any{review.Name, review.ListedSessions, review.UsedSessions, review.Uses})
	assert.True(t, review.LastUsed.IsZero())
}

func TestExtensions_OnlyInTemporaryFolders(t *testing.T) {
	db := openTestDB(t)
	for i, folder := range []string{"/tmp/try", "/home/dev/shop"} {
		h := newHistory(folder, start).prompt("a").answer(1)
		h.lists(agentlog.MCPServer, "tracker")
		if i == 0 {
			h.lists(agentlog.MCPServer, "fake")
		}
		store(t, db, mainFile(fmt.Sprint(i)), &h.Batch)
	}
	// A filter does not change what other sessions had.
	for _, filter := range []Filter{{}, {Projects: []string{repositoryID("/tmp/try")}}} {
		extensions, _, err := db.Extensions(context.Background(), &filter)
		require.NoError(t, err)
		only := map[string]bool{}
		for i := range extensions {
			only[extensions[i].Name] = extensions[i].OnlyTemporary
		}
		assert.Equal(t, map[string]bool{"fake": true, "tracker": false}, only)
	}
}

// A temporary folder stays one when it is joined with a project, also when its path is too old to be stored.
func TestExtensions_OnlyInJoinedTemporaryFolder(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	const temporary, shop = "/tmp/try", "/home/dev/shop"
	for folder, server := range map[string]string{temporary: "fake", shop: "tracker"} {
		h := newHistory(folder, start).prompt("a").answer(1)
		h.lists(agentlog.MCPServer, server).step(agentlog.Tool, "mcp__"+server+"__get", time.Second, func(*agentlog.Step) {})
		store(t, db, mainFile(server), &h.Batch)
	}
	require.NoError(t, db.AnswerSame(ctx, repositoryID(temporary), repositoryID(shop), true))
	only := func() map[string]bool {
		extensions, _, err := db.Extensions(ctx, &Filter{Projects: []string{repositoryID(shop)}})
		require.NoError(t, err)
		is := map[string]bool{}
		for i := range extensions {
			is[extensions[i].Name] = extensions[i].OnlyTemporary
		}
		return is
	}
	assert.Equal(t, map[string]bool{"fake": true, "tracker": false}, only())
	require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error {
		_, err := q.ExpireRepositories(ctx, time.Now().UnixMicro())
		return err
	}))
	assert.Equal(t, map[string]bool{"fake": true, "tracker": false}, only())
}

// Codex gives each app of the user a server name with two underscores in it, and it has more
// than one way to write a call. Only the listed names say where the server ends.
func TestExtensions_AppsOfCodex(t *testing.T) {
	db := openTestDB(t)
	one := day(2, "a")
	for call, tool := range map[string]string{
		"mcp__codex_apps__boards__list_cards":     "codex_apps__boards list_cards",
		"mcp__codex_apps__boards_list_tags":       "codex_apps__boards list_tags",
		"mcp__codex_apps__boards_team__add_card":  "codex_apps__boards_team add_card",
		"mcp__codex_apps__boards-team__drop-card": "codex_apps__boards_team drop-card",
		"mcp__codex_apps__boards.list_cards":      "codex_apps__boards list_cards",
		"mcp__codex_apps__boards.team_list":       "codex_apps__boards team_list",
		"mcp__codex_apps__boards-team.add.card":   "codex_apps__boards_team add.card",
		"mcp__codex_apps__other__look":            "codex_apps other__look",
		"mcp__codex_apps__other.look":             "codex_apps other.look",
		"mcp__music-studio__play":                 "music_studio play",
		"mcp__drafts__save":                       "drafts_ save",
		"mcp__notes_old__add":                     "notes_old add",
		"mcp__notes__add":                         "notes add",
		"mcp__notes":                              "notes ",
	} {
		server, name, _ := strings.Cut(tool, " ")
		listed := []string{"codex_apps", "codex_apps__boards", "codex_apps__boards_team", "music_studio", "drafts_", "notes"}
		key, got := listedServers{agentlog.Codex: listed}.usedExtension(agentlog.Codex, call, nil)
		assert.Equal(t, []string{server, name}, []string{key.name, got}, call)
	}
	key, tool := listedServers{agentlog.ClaudeCode: {"foo_bar", "foo__bar"}}.usedExtension(agentlog.ClaudeCode, "mcp__foo__bar__look", nil)
	assert.Equal(t, []string{"foo", "bar__look"}, []string{key.name, tool}, "the reader of Claude Code cuts there too")

	one.call("mcp__codex_apps__boards__list_cards", agentlog.OK)
	// It lists nothing, so the other sessions of the agent say it.
	two := day(1, "b").call("mcp__codex_apps__boards.list_cards", agentlog.OK)
	one.Listed = []agentlog.Extension{{Kind: agentlog.MCPServer, Name: "codex_apps__boards"}}
	store(t, db, codexFile("one"), &one.Batch)
	store(t, db, codexFile("two"), &two.Batch)

	extensions, _, err := db.Extensions(context.Background(), &Filter{})
	require.NoError(t, err)
	require.Len(t, extensions, 1)
	assert.Equal(t, []any{"codex_apps__boards", 2, int64(2)}, []any{extensions[0].Name, extensions[0].UsedSessions, extensions[0].Uses})
	assert.Equal(t, []FacetValue{{Value: "list_cards", Count: 2}}, extensions[0].Tools)
}

// A skill that the agent says it has in use counts once, and only in a session that shows no
// other use.
func TestExtensions_SkillsInUse(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	inUse := []agentlog.Invoked{{Skill: "deploy", At: start}, {Skill: "deploy", At: start.Add(time.Hour)}}
	one := newHistory("/home/dev/shop", start).prompt("a").answer(1)
	one.Listed, one.Invoked = []agentlog.Extension{{Kind: agentlog.Skill, Name: "deploy"}}, inUse
	two := newHistory("/home/dev/shop", start.Add(time.Minute)).prompt("b").answer(1).
		step(agentlog.Tool, "Skill", time.Second, func(step *agentlog.Step) { step.Skill = "deploy" })
	two.Invoked = inUse
	store(t, db, mainFile("one"), &one.Batch)
	store(t, db, mainFile("two"), &two.Batch)
	extensions, _, err := db.Extensions(ctx, &Filter{})
	require.NoError(t, err)
	require.Len(t, extensions, 1)
	assert.Equal(t, []any{2, 2, int64(2)}, []any{extensions[0].ListedSessions, extensions[0].UsedSessions, extensions[0].Uses})
	assert.Equal(t, start.Add(time.Hour), extensions[0].LastUsed)

	// A session that goes on from the first one has the same skill in use.
	three := newHistory("/home/dev/shop", start).prompt("a").answer(1)
	three.at = start.Add(2 * time.Hour)
	three.prompt("go on").answer(1)
	three.Invoked = inUse
	store(t, db, mainFile("three"), &three.Batch)
	require.NotContains(t, sessionLine(t, db, "three"), "0 inherited")
	extensions, _, err = db.Extensions(ctx, &Filter{})
	require.NoError(t, err)
	assert.Equal(t, []any{2, int64(2)}, []any{extensions[0].UsedSessions, extensions[0].Uses})
}

// The use of a skill that the user typed is at the answer itself, and has its model too.
func TestExtensions_ATypedSkillHasItsModel(t *testing.T) {
	db := openTestDB(t)
	one := newHistory("/home/dev/shop", start).prompt("/deploy").answer(1)
	one.Steps[0].Skill = "deploy"
	store(t, db, mainFile("one"), &one.Batch)
	extensions, _, err := db.Extensions(context.Background(), &Filter{})
	require.NoError(t, err)
	require.Len(t, extensions, 1)
	assert.Equal(t, []ExtensionUse{{Agent: agentlog.ClaudeCode, Model: "model", Uses: 1}}, extensions[0].UsedBy)
}

func TestHealth(t *testing.T) {
	db := openTestDB(t)
	batch := newHistory("/home/dev/shop", start).prompt("a").answer(1)
	batch.Records, batch.KnownRecords, batch.SkippedLines = 10, 8, 1
	batch.Unknowns = []agentlog.Unknown{{Level: "record_type", Name: "new-thing", Count: 2, Version: "1.0.0"}}
	store(t, db, mainFile("one"), &batch.Batch)
	later := newHistory("/home/dev/shop", start.Add(time.Hour)).prompt("b").answer(1)
	later.Unknowns = []agentlog.Unknown{{Level: "record_type", Name: "new-thing", Count: 1, Version: "0.9.0"}}
	later.Versions = []string{"0.10.0", "0.9.0"}
	store(t, db, mainFile("two"), &later.Batch)
	agents, err := db.Health(context.Background())
	require.NoError(t, err)
	assert.Equal(t, []AgentHealth{{
		Agent: agentlog.ClaudeCode, Files: 2, Records: 10, KnownRecords: 8, SkippedLines: 1,
		Unknown:  []Unknown{{Level: "record_type", Name: "new-thing", Count: 3, FirstVersion: "0.9.0"}},
		Versions: []VersionUse{{Version: "1.0.0", Sessions: 1}, {Version: "0.10.0", Sessions: 1}, {Version: "0.9.0", Sessions: 1}},
	}}, agents)
}

// A long session is read in pages, with no step lost between two of them.
func TestSteps_TenThousand(t *testing.T) {
	t.Parallel()
	db, ctx := openTestDB(t), context.Background()
	long := newHistory("/home/dev/shop", start)
	for range 100 {
		long.prompt("next")
		for range 50 {
			long.answer(1).command(&agentlog.Command{Text: "ls"}, agentlog.OK, time.Second)
		}
	}
	store(t, db, mainFile("long"), &long.Batch)

	seen := int64(0)
	for query := (StepQuery{SessionID: "long", Limit: 3_000}); ; {
		page, err := db.Steps(ctx, &query)
		require.NoError(t, err)
		require.Equal(t, int64(10_000), page.Total)
		for i := range page.Steps {
			seen++
			require.Equal(t, seen, page.Steps[i].Ref.Seq)
		}
		if !page.More {
			break
		}
		query.After = seen
	}
	assert.Equal(t, int64(10_000), seen)
	detail, err := db.Session(ctx, "long")
	require.NoError(t, err)
	assert.Len(t, detail.Requests, 100)
}

// A subagent can start with a copy of its parent. Its session counts each step once.
func TestSession_SubagentsWithACopyOfTheirParent(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	parent := func() *history {
		return newHistory("/home/dev/shop", start).prompt("a").answer(100).command(failedCheck(), agentlog.OK, time.Second).
			step(agentlog.Tool, "Task", time.Minute, func(step *agentlog.Step) { step.SourceID = "call-t1" })
	}
	store(t, db, mainFile("one"), &parent().Batch)
	for i, id := range []string{"sub", "sub2"} {
		source, h := subagentFile("one"), parent()
		source.Key, source.Subagent.ID = "key-"+id, id
		h.at = h.at.Add(time.Duration(i) * time.Second) // The answers are no copies of each other.
		store(t, db, source, &h.answer(10).Batch)
	}
	detail, err := db.Session(ctx, "one")
	require.NoError(t, err)
	assert.Equal(t, int64(3), detail.Requests[0].Steps)
	assert.Equal(t, 1, detail.ProblemTotal)
	require.Len(t, detail.Subagents, 2)
	for _, subagent := range detail.Subagents {
		assert.Equal(t, int64(1), subagent.Steps)
		require.NotNil(t, subagent.ParentStep)
		assert.Empty(t, subagent.ParentStep.SubagentID)
	}
	page, err := db.Steps(ctx, &StepQuery{SessionID: "one", Limit: 10})
	require.NoError(t, err)
	assert.Len(t, page.Steps, 3, "a step that started two subagents is one step")
}

// A call without a result can still run while its session is live.
func TestSteps_StillRunning(t *testing.T) {
	db := openTestDB(t)
	for id, at := range map[string]time.Time{"now": time.Now(), "before": time.Now().Add(-time.Hour)} {
		h := newHistory("/home/dev/shop", at).prompt("a").answer(1).
			step(agentlog.Tool, "Bash", 0, func(step *agentlog.Step) { step.Mark, step.End = agentlog.NoResult, time.Time{} })
		store(t, db, mainFile(id), &h.Batch)
	}
	for id, want := range map[string]agentlog.Mark{"now": "", "before": agentlog.NoResult} {
		page, err := db.Steps(context.Background(), &StepQuery{SessionID: id, Limit: 10})
		require.NoError(t, err)
		assert.Equal(t, want, page.Steps[1].Mark, id)
		assert.Nil(t, page.Steps[1].EndedAt, id)
	}
}

// A session is live while the agent adds records to it, whenever Continua read the file.
func TestSessions_Live(t *testing.T) {
	db := openTestDB(t)
	store(t, db, mainFile("now"), &newHistory("/home/dev/shop", time.Now()).prompt("a").answer(1).Batch)
	store(t, db, mainFile("before"), &newHistory("/home/dev/shop", time.Now().Add(-time.Hour)).prompt("b").answer(1).Batch)
	page, err := db.Sessions(context.Background(), &SessionQuery{Limit: 10})
	require.NoError(t, err)
	require.Len(t, page.Sessions, 2)
	assert.True(t, page.Sessions[0].Live)
	assert.False(t, page.Sessions[1].Live)
	quarters, err := db.Quarters(context.Background(), &Filter{})
	require.NoError(t, err)
	for _, quarter := range quarters {
		assert.Equal(t, quarter.Session.ID == "now", quarter.Session.Live, "a check that failed is no problem yet")
	}
}

// A program can wrap the prompt that it sends. The list of requests shows what is inside.
func TestSession_RequestWithoutTheTagsAroundIt(t *testing.T) {
	db := openTestDB(t)
	store(t, db, mainFile("wrapped"), &day(1, "<job id=\"1\">\n<text>Sort the ships</text>\n</job>").Batch)
	detail, err := db.Session(context.Background(), "wrapped")
	require.NoError(t, err)
	assert.Equal(t, "Sort the ships", detail.Requests[0].Prompt)
	assert.True(t, detail.Requests[0].PromptCut)
}
