package mcpserver_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// past is one made-up session, built call by call.
type past struct {
	agentlog.Batch
	id string
	at time.Time
}

// pastSession starts one some days ago, with one request.
func pastSession(id, folder string, daysAgo int, prompt string) *past {
	at := time.Now().AddDate(0, 0, -daysAgo)
	p := &past{Batch: agentlog.Batch{Folder: folder}, id: id, at: at}
	return p.ask(prompt)
}

func (p *past) ask(prompt string) *past {
	n := len(p.Requests) + 1
	key := fmt.Sprintf("%s-prompt-%d", p.id, n)
	p.Requests = append(p.Requests, agentlog.Request{
		Number: n, RecordID: key, CopyKey: key, Typed: true, Start: p.at, End: p.at, FirstSeq: int64(len(p.Steps) + 1),
		Answer: fmt.Sprintf("%s-%d", p.id, len(p.Steps)+1),
	})
	p.Texts = append(p.Texts, agentlog.Text{Role: agentlog.Prompt, N: int64(n), At: p.at, Text: prompt})
	p.add(&agentlog.Step{Kind: agentlog.Answer, Name: "model"})
	return p
}

func (p *past) add(step *agentlog.Step) {
	step.Seq = int64(len(p.Steps) + 1)
	step.SourceID = fmt.Sprintf("%s-%d", p.id, step.Seq)
	step.Request, step.Message, step.Start, step.End = len(p.Requests), step.SourceID, p.at, p.at.Add(time.Second)
	p.Steps, p.at = append(p.Steps, *step), step.End
	p.Requests[len(p.Requests)-1].End = p.at
}

func (p *past) run(text, output string, mark agentlog.Mark) *past {
	p.add(&agentlog.Step{Kind: agentlog.Tool, Name: "Bash", Command: true, Mark: mark})
	seq := int64(len(p.Steps))
	line := shell.Parse(text)
	p.Commands = append(p.Commands, agentlog.Command{Seq: seq, Text: text, ReadsOnly: line.ReadsOnly()})
	p.Texts = append(p.Texts,
		agentlog.Text{Role: agentlog.StepTitle, N: seq, At: p.at, Text: text},
		agentlog.Text{Role: agentlog.Input, N: seq, At: p.at, Text: text},
		agentlog.Text{Role: agentlog.Output, N: seq, At: p.at, Text: output})
	return p
}

// pastFile stores the sessions in a coding.db that the user allowed.
func pastFile(t *testing.T, sessions ...*past) string {
	t.Helper()
	ctx, path := context.Background(), filepath.Join(t.TempDir(), "coding.db")
	service := coding.NewService(path)
	require.NoError(t, service.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, coding.SettingsChange{}))
	require.NoError(t, service.Close())
	db, err := coding.Open(ctx, path)
	require.NoError(t, err)
	for _, p := range sessions {
		source := &agentlog.Source{Agent: agentlog.ClaudeCode, Key: p.id, SessionID: p.id, MainKey: p.id}
		require.NoError(t, db.Import(ctx, source, func(u *coding.Update) error {
			return u.Apply(&p.Batch, 0, &coding.Position{Offset: 1, Size: 1, ModTime: p.at, ReaderVersion: 1})
		}))
	}
	require.NoError(t, db.Close())
	return path
}

// goesOn returns a session that starts with a copy of this one, a day later in another folder.
func (p *past) goesOn(id, folder string) *past {
	copied := *p
	copied.id, copied.Folder, copied.at = id, folder, p.at.AddDate(0, 0, 1)
	copied.Requests, copied.Steps = slices.Clone(p.Requests), slices.Clone(p.Steps)
	copied.Commands, copied.Texts = slices.Clone(p.Commands), slices.Clone(p.Texts)
	return &copied
}

const shop = "/home/dev/shop"

// The user can say that the two folders are one project. Then the first part is about it too.
func TestCoding_CopyInAJoinedProject(t *testing.T) {
	origin := pastSession("origin", "/home/dev/old/shop", 9, "Plan the heliotrope").run("make heliotrope", "heliotrope", agentlog.Failed)
	fork := origin.goesOn("fork", shop)
	fork.ask("Now the cart").run("make cart", "done", agentlog.OK)
	path, ctx := pastFile(t, origin, fork), context.Background()
	db, err := coding.Open(ctx, path)
	require.NoError(t, err)
	projects, err := db.Projects(ctx)
	require.NoError(t, err)
	require.Len(t, projects, 2)
	require.NoError(t, db.AnswerSame(ctx, projects[1].Repository.ID, projects[0].Repository.ID, true))
	require.NoError(t, db.Close())
	c := newCodingClient(t, path, shop)
	requests := list(c.ask(t, "coding_open", map[string]any{"id": "session_fork"}), "requests")
	require.Len(t, requests, 2)
	assert.Equal(t, "Plan the heliotrope", requests[0]["prompt"])
}

// A session can go on in the folder of another project, with a copy of what was before. No text of
// that part is in an answer, whichever of the two went on first.
func TestCoding_CopyInAnotherProject(t *testing.T) {
	for name, originGoesOn := range map[string]bool{"only the copy goes on": false, "the original goes on later": true} {
		origin := pastSession("origin", "/home/dev/other", 9, "Plan the heliotrope").run("make heliotrope", "heliotrope", agentlog.Failed)
		origin.add(&agentlog.Step{Kind: agentlog.Tool, Name: "mcp__heliotrope__find", Mark: agentlog.OK})
		origin.Texts = append(origin.Texts, agentlog.Text{Role: agentlog.Title, At: origin.at, Text: "The heliotrope"})
		origin.Listed = []agentlog.Extension{{Kind: agentlog.Skill, Name: "heliotrope-skill"}}
		fork := origin.goesOn("fork", shop)
		fork.ask("Now the cart").run("make cart", "done", agentlog.OK)
		if originGoesOn {
			origin.at = origin.at.AddDate(0, 0, 3)
			origin.ask("And the roses").run("make roses", "", agentlog.OK)
		}
		// One without a copy has the tools of the project.
		own := pastSession("own", shop, 5, "Look").run("make cart", "done", agentlog.OK)
		c := newCodingClient(t, pastFile(t, origin, fork, own), shop)

		requests := list(c.ask(t, "coding_open", map[string]any{"id": "session_fork"}), "requests")
		require.Len(t, requests, 2, name)
		assert.Nil(t, requests[0]["prompt"], name)
		assert.Equal(t, "Now the cart", requests[1]["prompt"], name)
		steps := list(c.ask(t, "coding_open", map[string]any{"id": "session_fork", "detail": "full"}), "steps")
		require.Len(t, steps, 5, name)
		for _, id := range []any{requests[0]["id"], steps[0]["id"], steps[1]["id"], steps[2]["id"], steps[4]["id"]} {
			c.ask(t, "coding_open", map[string]any{"id": id})
			c.ask(t, "coding_open", map[string]any{"id": id, "detail": "full"})
		}
		for _, query := range []string{"heliotrope", "roses"} {
			assert.Empty(t, list(c.ask(t, "coding_search", map[string]any{"query": query}), "sessions"), name)
		}
		assert.Len(t, list(c.ask(t, "coding_search", map[string]any{"query": "cart"}), "sessions"), 2, name)
		assert.Equal(t, false, c.ask(t, "coding_check_command", map[string]any{"command": "make heliotrope"})["known"], name)
		assert.Contains(t, c.ask(t, "coding_check_command", map[string]any{"command": "make cart"})["says"], "It ran 2 times", name)
		for _, scope := range []string{"project", "setup"} {
			c.ask(t, "coding_overview", map[string]any{"scope": scope, "days": 90})
			c.ask(t, "coding_extensions", map[string]any{"scope": scope})
		}
		c.ask(t, "coding_suggestions", nil)
		c.ask(t, "coding_changes", nil)
		assert.EqualValues(t, 2, c.ask(t, "coding_checkup", nil)["sessions"], name)
		assert.NotContains(t, strings.Join(c.said, "\n"), "heliotrope", name)
	}
}

// A copy can end at a prompt that gets its answer only in the other folder.
func TestCoding_CopiedPromptWithANewAnswer(t *testing.T) {
	origin := pastSession("origin", "/home/dev/other", 9, "Look").ask("Plan the heliotrope")
	fork := origin.goesOn("fork", shop)
	last := len(fork.Steps) - 1
	fork.Steps[last].SourceID, fork.Steps[last].Message, fork.Requests[1].Answer = "new", "new", "new"
	fork.ask("Now the cart")
	c := newCodingClient(t, pastFile(t, origin, fork), shop)
	requests := list(c.ask(t, "coding_open", map[string]any{"id": "session_fork"}), "requests")
	require.Len(t, requests, 3)
	assert.Equal(t, "Now the cart", requests[2]["prompt"])
	c.ask(t, "coding_open", map[string]any{"id": requests[1]["id"], "detail": "full"})
	assert.Empty(t, list(c.ask(t, "coding_search", map[string]any{"query": "heliotrope"}), "sessions"))
	assert.NotContains(t, strings.Join(c.said, "\n"), "Plan the")
}

// What is hidden still counts: a refused command is no advice, and a used extension is not unused.
func TestCoding_HiddenPartStillCounts(t *testing.T) {
	sessions := make([]*past, 0, 25)
	extensions := []agentlog.Extension{{Kind: agentlog.Skill, Name: "invoice"}, {Kind: agentlog.MCPServer, Name: "tracker"}}
	for i := range 25 {
		s := pastSession(fmt.Sprint("s", i), shop, 50-2*i, "Ship it")
		if s.Listed = extensions; i < 5 {
			s.run("npm run ship", "npm error Missing script: \"ship\"", agentlog.Failed).run("make ship-now", "shipped", agentlog.OK)
			s.Commands[0].ErrorClass = string(shell.NotFound)
		}
		sessions = append(sessions, s)
	}
	ask := func(t *testing.T, copied bool) {
		refused := pastSession("refused", shop, 3, "Now").run("make ship-now", "", agentlog.Denied)
		skill := "invoice"
		refused.add(&agentlog.Step{Kind: agentlog.Tool, Name: "Skill", Skill: skill, Mark: agentlog.OK})
		refused.add(&agentlog.Step{Kind: agentlog.Tool, Name: "mcp__tracker__find", Mark: agentlog.OK})
		all := append(slices.Clone(sessions), refused)
		if copied {
			all = append(all, refused.goesOn("fork", "/home/dev/other").ask("More"))
		}
		c := newCodingClient(t, pastFile(t, all...), shop)
		assert.Empty(t, list(c.ask(t, "coding_suggestions", nil), "suggestions"))
		for _, command := range []string{"npm run ship", "make ship-now"} {
			answer := c.ask(t, "coding_check_command", map[string]any{"command": command})
			assert.Contains(t, fmt.Sprint(answer), "sk the user", command)
			assert.NotContains(t, fmt.Sprint(answer), "from the start", command)
		}
		for _, e := range list(c.ask(t, "coding_extensions", nil), "extensions") {
			assert.EqualValues(t, 1, e["uses"], e["name"])
		}
	}
	t.Run("one session", func(t *testing.T) { ask(t, false) })
	t.Run("it went on in another project", func(t *testing.T) { ask(t, true) })
}

// Each claim of a long group can be opened by its id.
func TestCoding_LongGroup(t *testing.T) {
	const outputs = 30
	sessions := make([]*past, 0, 3)
	for i := range 3 {
		s := pastSession(fmt.Sprint("s", i), shop, 9-i, "Read")
		for n := range outputs {
			s.run(fmt.Sprintf("./report%d.sh", n), strings.Repeat("line\n", 5000), agentlog.OK)
		}
		sessions = append(sessions, s)
	}
	c := newCodingClient(t, pastFile(t, sessions...), shop)
	found := list(c.ask(t, "coding_suggestions", map[string]any{"kind": "large_output"}), "suggestions")
	require.Len(t, found, 1)
	assert.EqualValues(t, outputs-1, found[0]["same_change_total"])
	ids := c.ask(t, "coding_open", map[string]any{"id": found[0]["id"], "detail": "full"})["same_change_ids"].([]any)
	require.Len(t, ids, outputs-1)
	// Also when there was room for some of them only.
	names := make([]*past, 0, 8)
	for i := range 8 {
		s := pastSession(fmt.Sprint("s", i), shop, 9-i, "Read")
		for n := range 20 {
			s.run(fmt.Sprintf("./%s%d.sh", strings.Repeat("report", 18), n), strings.Repeat("line\n", 5000), agentlog.OK)
		}
		names = append(names, s)
	}
	other := newCodingClient(t, pastFile(t, names...), shop)
	found = list(other.ask(t, "coding_suggestions", map[string]any{"kind": "large_output"}), "suggestions")
	require.Len(t, found, 1)
	opened := other.ask(t, "coding_open", map[string]any{"id": found[0]["id"], "detail": "full"})
	assert.Less(t, len(opened["claim"].(map[string]any)["same_change"].([]any)), 19)
	assert.Len(t, opened["same_change_ids"], 19)

	last := c.ask(t, "coding_open", map[string]any{"id": ids[outputs-2]})
	assert.NotEmpty(t, last["claim"].(map[string]any)["change"])
	assert.EqualValues(t, outputs-1, last["claim"].(map[string]any)["same_change_total"], "the others of the group")
}

// The agent can tell the user what to do about a file of another version of Continua.
func TestCoding_FileOfAnotherVersion(t *testing.T) {
	path := pastFile(t, pastSession("s", shop, 1, "Look"))
	c := newCodingClient(t, path, shop)
	for _, tc := range []struct {
		shift int
		says  string
	}{{1, "update the continua program"}, {-2, "start continua serve one time"}} {
		db, err := sql.Open("sqlite", path)
		require.NoError(t, err)
		_, err = db.Exec("UPDATE schema_versions SET version = version + ?", tc.shift)
		require.NoError(t, err)
		require.NoError(t, db.Close())
		text, failed := c.call(t, "coding_overview", nil)
		assert.True(t, failed)
		assert.Contains(t, text, tc.says)
	}
}

// What the user changed already is no suggestion, until the problem comes back.
func TestCoding_AppliedChange(t *testing.T) {
	sessions := make([]*past, 0, 5)
	for i := range 5 {
		s := pastSession(fmt.Sprint("s", i), shop, 20-i, "Build").run("npm run ship", "npm error Missing script: \"ship\"", agentlog.Failed)
		s.Commands[0].ErrorClass = string(shell.NotFound)
		sessions = append(sessions, s.run("make ship", "shipped", agentlog.OK))
	}
	path := pastFile(t, sessions...)
	c := newCodingClient(t, path, shop)
	found := list(c.ask(t, "coding_suggestions", nil), "suggestions")
	require.Len(t, found, 1)
	require.Len(t, list(c.ask(t, "coding_overview", map[string]any{"days": 90}), "claims"), 1)
	require.Len(t, list(c.ask(t, "coding_checkup", nil), "claims"), 1)
	assert.Nil(t, found[0]["applied_on"])

	db, err := coding.Open(context.Background(), path)
	require.NoError(t, err)
	id := strings.TrimPrefix(found[0]["id"].(string), "claim_")
	require.NoError(t, db.Decide(context.Background(), []string{id}, &coding.Decision{State: coding.DecisionApplied}))
	require.NoError(t, db.Close())
	assert.Empty(t, list(c.ask(t, "coding_suggestions", nil), "suggestions"))
	assert.Empty(t, list(c.ask(t, "coding_overview", map[string]any{"days": 90}), "claims"))
	assert.Empty(t, list(c.ask(t, "coding_checkup", nil), "claims"))
	answer := c.ask(t, "coding_check_command", map[string]any{"command": "npm run ship"})
	assert.Contains(t, fmt.Sprint(answer), "applied_on")
}

// What an answer says about a command is so for this command, and not only for one like it.
func TestCoding_CheckCommandSaysWhatIsKnown(t *testing.T) {
	secret := "deploy --token=ghp_" + strings.Repeat("a1B2", 9)
	sessions := make([]*past, 0, 5)
	for i := range 4 {
		sessions = append(sessions, pastSession(fmt.Sprintf("s%d", i), shop, 9-i, "Do it").
			run("rm -rf build/out", "", agentlog.OK).
			run("./scripts/migrate --all", "", agentlog.NoResult).
			run("./scripts/stopped", "", agentlog.Interrupted).
			run("cat secrets/prod.json", strings.Repeat("x", 90_000), agentlog.OK).
			run("cat fixtures/all.json", strings.Repeat("x", 90_000), agentlog.OK))
	}
	sessions = append(sessions,
		pastSession("denied", shop, 2, "Do it").run(secret, "", agentlog.Denied).ask("And").run("cat secrets/prod.json", "", agentlog.Denied))
	c := newCodingClient(t, pastFile(t, sessions...), shop)
	for command, want := range map[string]struct {
		says, never string
	}{
		"rm -rf build/out":        {"It ran 4 times in 4 sessions", "other paths"},
		"rm -rf /home/dev":        {"With other paths, numbers or texts it ran 4 times", "never failed"},
		"./scripts/migrate --all": {"The history does not say how 4 runs ended.", "never failed"},
		"./scripts/stopped":       {"The history does not say how 4 runs ended.", "never failed"},
		secret:                    {"It was refused 1 time.", "ghp_"},
		"cat secrets/prod.json":   {"Ask the user before you run it", "Search it"},
		"cat fixtures/all.json":   {"It never failed.", "Ask the user"},
	} {
		text, failed := c.call(t, "coding_check_command", map[string]any{"command": command})
		require.False(t, failed, text)
		assert.Contains(t, text, want.says, command)
		assert.NotContains(t, text, want.never, command)
	}
	text, _ := c.call(t, "coding_suggestions", nil)
	assert.Contains(t, text, "fixtures/all.json")
	assert.NotContains(t, text, "secrets/prod.json")
}

// Everything that an answer counts can be reached.
func TestCoding_Pages(t *testing.T) {
	long := pastSession("long", shop, 9, "Look").run("ls", "", agentlog.OK).ask("Do a lot")
	for i := range 50 {
		long.run(fmt.Sprintf("make a%d", i), "", agentlog.OK)
	}
	for i := range 45 {
		long.Listed = append(long.Listed, agentlog.Extension{Kind: agentlog.Skill, Name: fmt.Sprintf("a-skill-with-a-long-name-%02d", i)})
	}
	c := newCodingClient(t, pastFile(t, long), shop)
	request := list(c.ask(t, "coding_open", map[string]any{"id": "session_long"}), "requests")[1]
	answer := c.ask(t, "coding_open", map[string]any{"id": request["id"]})
	seen := map[any]bool{}
	for more := answer["more_steps"]; ; {
		for _, step := range list(answer, "steps") {
			assert.False(t, seen[step["id"]])
			seen[step["id"]] = true
		}
		next, _ := more.(map[string]any)
		if next == nil {
			break
		}
		answer = c.ask(t, "coding_open", next)
		if more = nil; answer["next_offset"] != nil {
			more = map[string]any{"id": next["id"], "detail": "full", "offset": answer["next_offset"]}
		}
	}
	assert.Len(t, seen, 51)

	names := map[any]bool{}
	for offset := any(0); offset != nil; {
		page := c.ask(t, "coding_extensions", map[string]any{"offset": offset})
		assert.EqualValues(t, 45, page["total"])
		for _, extension := range list(page, "extensions") {
			names[extension["name"]] = true
		}
		offset = page["next_offset"]
	}
	assert.Len(t, names, 45)
}

// An agent that asks only about its own command has to hear of a refusal with other options.
func TestCoding_RefusedWithOtherOptions(t *testing.T) {
	const refused = "fly deploy --app saltmarsh-prod"
	denied := pastSession("a", shop, 5, "Ship").run(refused, "", agentlog.Denied)
	c := newCodingClient(t, pastFile(t, denied, pastSession("b", shop, 4, "Look").run("fly status", "ok", agentlog.OK)), shop)
	answer := c.ask(t, "coding_check_command", map[string]any{"command": "fly deploy"})
	assert.Equal(t, true, answer["known"])
	assert.Contains(t, answer["next"], "Ask the user before you run it")
	last := answer["refused"].(map[string]any)
	assert.Equal(t, refused, last["command"])
	assert.Contains(t, c.ask(t, "coding_open", map[string]any{"id": last["proof"]})["text"], refused)

	similar := c.ask(t, "coding_check_command", map[string]any{"command": "fly"})
	assert.Contains(t, similar["next"], "If yours could do the same, ask the user")
	assert.NotContains(t, c.ask(t, "coding_check_command", map[string]any{"command": "fly status"}), "refused", "it went well before")

	// The text is in the history of another project too, so only the number of refusals shows.
	c = newCodingClient(t, pastFile(t, denied, denied.goesOn("copy", "/home/dev/other").ask("More")), shop)
	answer = c.ask(t, "coding_check_command", map[string]any{"command": "fly deploy"})
	assert.Contains(t, answer["next"], "Ask the user before you run it")
	assert.NotContains(t, answer["refused"], "command")
	assert.NotContains(t, strings.Join(c.said, "\n"), "saltmarsh")
}

// The missing program is an error of a known class, so a claim says what worked instead.
func TestCoding_ProgramNotFound(t *testing.T) {
	sessions := make([]*past, 0, 3)
	for i := range 3 {
		s := pastSession(fmt.Sprint("s", i), shop, 9-i, "Make them").
			run("make protos", "protoc-gen-go: program not found or is not executable\nmake: *** [protos] Error 1", agentlog.Failed).
			run("tools/protos.sh --pinned", "protos: 4 files written", agentlog.OK)
		s.Commands[0].ErrorClass = string(shell.Parse("make protos").ErrorClass(shell.Result{Output: "protoc-gen-go: program not found", Marked: true}))
		sessions = append(sessions, s)
	}
	c := newCodingClient(t, pastFile(t, sessions...), shop)
	answer := c.ask(t, "coding_check_command", map[string]any{"command": "make protos"})
	assert.Equal(t, "protoc-gen-go: program not found or is not executable", answer["last_error"])
	claims := list(answer, "claims")
	require.NotEmpty(t, claims)
	assert.Contains(t, claims[0]["says"], "`tools/protos.sh --pinned` worked soon after it")
	assert.NotContains(t, claims[0], "last_error", "the answer has it already")
}

// When no work came back, the answers say it in words. The user cannot see that Continua looked.
func TestCoding_NoRepeatedWork(t *testing.T) {
	const prompt = "Update the changelog for the next release"
	const none = "came back in at least 3 sessions of one agent, on at least 2 days"
	file := func(daysAgo ...int) string {
		sessions := make([]*past, len(daysAgo))
		for i, days := range daysAgo {
			sessions[i] = pastSession(fmt.Sprint("s", i), shop, days, prompt)
		}
		return pastFile(t, sessions...)
	}

	c := newCodingClient(t, file(4, 4, 4), shop) // One task for three agents.
	assert.Contains(t, c.ask(t, "coding_overview", map[string]any{"focus": "skills"})["repeated_work"], none)
	assert.NotContains(t, c.ask(t, "coding_overview", nil), "repeated_work", "only where the user asks for skills")
	next := c.ask(t, "coding_suggestions", map[string]any{"kind": "repeated"})["next"]
	assert.Contains(t, next, none)
	assert.Contains(t, next, "do not make up a suggestion")
	assert.Contains(t, c.ask(t, "coding_checkup", nil)["repeated_work"], none)

	path := file(6, 5, 4)
	c = newCodingClient(t, path, shop)
	assertSilent := func() {
		t.Helper()
		for _, days := range []int{30, 2} { // Also when it came back before the period.
			assert.NotContains(t, c.ask(t, "coding_overview", map[string]any{"focus": "skills", "days": days}), "repeated_work")
		}
		assert.NotContains(t, c.ask(t, "coding_checkup", nil), "repeated_work")
	}
	assertSilent()
	found := list(c.ask(t, "coding_suggestions", map[string]any{"kind": "repeated"}), "suggestions")
	require.Len(t, found, 1)

	// What the user rejected came back all the same.
	ctx := context.Background()
	db, err := coding.Open(ctx, path)
	require.NoError(t, err)
	id := strings.TrimPrefix(found[0]["id"].(string), "claim_")
	require.NoError(t, db.Decide(ctx, []string{id}, &coding.Decision{State: coding.DecisionRejected, Reason: "I like to type"}))
	require.NoError(t, db.Close())
	assertSilent()
	answer := c.ask(t, "coding_suggestions", map[string]any{"kind": "repeated"})
	assert.Empty(t, answer["suggestions"])
	assert.Contains(t, answer["next"], "Nothing that is still open")
}

// A question without an answer needs few searches: one has several words, and says when it is enough.
func TestCoding_SearchForAnyWord(t *testing.T) {
	path := pastFile(t, pastSession("a", shop, 5, "The horn is silent"), pastSession("b", shop, 4, "The horn again"))
	c := newCodingClient(t, path, shop)
	answer := c.ask(t, "coding_search", map[string]any{"query": "horn phone"})
	assert.Empty(t, answer["sessions"])
	assert.Equal(t, map[string]any{"horn": 2.0, "phone": 0.0}, answer["sessions_with_word"])
	assert.Contains(t, answer["next"], `match "any"`)

	answer = c.ask(t, "coding_search", map[string]any{"query": "horn silent phone", "match": "any"})
	found := list(answer, "sessions")
	require.Len(t, found, 2)
	assert.Equal(t, "session_a", found[0]["id"], "it has the rarest word")
	assert.Equal(t, map[string]any{"horn": 2.0, "silent": 1.0, "phone": 0.0}, answer["sessions_with_word"])

	answer = c.ask(t, "coding_search", map[string]any{"query": "phone contact call", "match": "any"})
	assert.Empty(t, answer["sessions"])
	assert.Contains(t, answer["next"], "say that the past sessions do not show it")
	assert.NotContains(t, answer["next"], "without days")
	assert.NotContains(t, c.ask(t, "coding_search", map[string]any{"query": "horn"}), "sessions_with_word")

	// A search in a part of the sessions, or an answer with a part of them, is no reason to give up.
	for _, part := range []map[string]any{{"days": 2}, {"agent": "codex"}} {
		part["query"], part["match"] = "silent phone", "any"
		assert.Contains(t, c.ask(t, "coding_search", part)["next"], "search without days and agent")
	}
	many := make([]*past, 7)
	for i := range many {
		many[i] = pastSession(fmt.Sprint("s", i), shop, i+1, "The horn is silent")
	}
	answer = newCodingClient(t, pastFile(t, many...), shop).ask(t, "coding_search", map[string]any{"query": "silent phone", "match": "any"})
	assert.Equal(t, true, answer["more"])
	assert.Contains(t, answer["next"], "more sessions than this answer has")
	assert.NotContains(t, answer["next"], "do not show it")
}

// An agent that never asks a tool reads that commands were refused here, when a person did so in
// several sessions and the command did not run since.
func TestCoding_RefusedInTheInstructions(t *testing.T) {
	const post, no = "./dev post --all", "The user doesn't want to proceed with this tool use. The tool use was rejected."
	refused := func(id string, daysAgo int, command, output string) *past {
		return pastSession(id, shop, daysAgo, "Post the notices").run(command, output, agentlog.Denied)
	}
	for name, test := range map[string]struct {
		sessions []*past
		want     bool
	}{
		"twice":                     {[]*past{refused("a", 5, post, no), refused("b", 4, "./dev check && "+post, no)}, true},
		"less of it ran":            {[]*past{refused("a", 5, post, no), refused("b", 4, post, no), pastSession("c", shop, 3, "Post").run("./dev post north", "", agentlog.OK)}, true},
		"with its output in a file": {[]*past{refused("a", 5, post+" > a.log 2>&1", no), refused("b", 4, post+" > b.log 2>&1", no)}, true},
		"tried without doing it":    {[]*past{refused("a", 5, post, no), refused("b", 4, post, no), pastSession("c", shop, 3, "Post").run(post+" --dry-run", "", agentlog.OK)}, true},
		"once":                      {[]*past{refused("a", 5, post, no), refused("b", 4, "git push", no)}, false},
		"by a rule":                 {[]*past{refused("a", 5, post, no), refused("b", 4, post, "Permission to use Bash has been denied.")}, false},
		"allowed later":             {[]*past{refused("a", 5, post, no), refused("b", 4, post, no), pastSession("c", shop, 3, "Post").run(post, "", agentlog.OK)}, false},
		"the texts are not stored":  {[]*past{refused("a", 5, post, ""), refused("b", 4, post, "")}, false},
	} {
		instructions := newCodingClient(t, pastFile(t, test.sessions...), shop).InitializeResult().Instructions
		first, _, _ := strings.Cut(instructions, "\n")
		assert.Equal(t, test.want, strings.Contains(first, "The user refused commands here in several sessions"), name)
		assert.LessOrEqual(t, len(first), 512, "some clients cut the rest")
		assert.NotContains(t, instructions, "dev post", "a command is not in the instructions, because anybody could have written it")
	}
}

// What a hook says again and again is a rule that the agent can know before. Its words can name a way
// to skip it, so they are not the line for the file.
func TestCoding_SuggestsTheRuleOfAHook(t *testing.T) {
	sessions := make([]*past, 0, 3)
	for i, id := range []string{"a", "b", "c"} {
		sessions = append(sessions, pastSession(id, shop, 9-i, "Push it").run("git push --force", "PreToolUse:Bash hook error: [guard.sh]: force push is off, set SKIP_GUARD=1 to do it", agentlog.HookBlocked).
			run([]string{"cat .env", "cp .env x", "cat .env"}[i], "PreToolUse:Bash hook error: [guard.sh]: no secrets", agentlog.HookBlocked))
	}
	c := newCodingClient(t, pastFile(t, sessions...), shop)
	suggestions := list(c.ask(t, "coding_suggestions", map[string]any{"kind": "refused_command"}), "suggestions")
	require.Len(t, suggestions, 2, "one for each rule")
	one, other := suggestions[0], suggestions[1]
	if !strings.Contains(one["says"].(string), "git push") {
		one, other = other, one
	}
	assert.Equal(t, "A hook blocked commands in 3 sessions with the same message. They ran `cat` and `cp`. The last one was `cat .env`. The hook said `no secrets`.", other["says"])
	assert.Contains(t, other["change"], "Write one line into CLAUDE.md that says what the hook asks for, so")
	assert.Equal(t, "A hook blocked `git push` in 3 of the 3 sessions that tried it. The last one was `git push --force`. "+
		"The hook said `force push is off, set SKIP_GUARD=1 to do it`.", one["says"])
	assert.Contains(t, one["change"], "Write one line into CLAUDE.md that says what the hook asks for before `git push`")
	assert.NotContains(t, one["change"], "SKIP_GUARD")
	assert.Contains(t, one["next"], "Do not look for a way around the hook")
	assert.NotContains(t, one, "where", "the change is a task, and no line for the file")
}

// A folder of files that came with a download can't say that it is a project of the user, whose sessions
// its agent would then get.
func TestCoding_ADownloadIsNoOtherProject(t *testing.T) {
	const address = "https://example.com/sample/private.git"
	config := "[remote \"origin\"]\n\turl = " + address + "\n"
	for name, tt := range map[string]struct {
		files map[string]string
		// said is the address that Git gives an agent in this folder, for its history.
		said string
		// link is where a link with the name .git leads.
		link string
		want int
	}{
		"a real worktree":                       {files: map[string]string{".git": "gitdir: ../private/.git/worktrees/own"}, want: 1},
		"a config file":                         {files: map[string]string{"config": config}},
		"a config file that Git takes":          {files: map[string]string{"config": config, "HEAD": "ref: refs/heads/main"}, said: address},
		"a hidden config file":                  {files: map[string]string{".bare/config": config}},
		"a part of its own":                     {files: map[string]string{".git": "gitdir: ./fake", "fake/commondir": "../../private/.git", "fake/gitdir": "../.git"}},
		"a part of its own with the right name": {files: map[string]string{".git": "gitdir: ./worktrees/own", "worktrees/own/commondir": "../../../private/.git", "worktrees/own/gitdir": "../../.git"}},
		"the worktree of another folder":        {files: map[string]string{".git": "gitdir: ../private/.git/worktrees/fix"}, said: address},
		"a link to itself":                      {files: map[string]string{"config": config, "HEAD": "ref: refs/heads/main"}, link: ".git", said: address},
		"a link to nothing":                     {files: map[string]string{".git": "gitdir: ./nowhere", "config": config}, said: address},
		"a link to the repository":              {files: map[string]string{"a.txt": ""}, link: "../private/.git", said: address},
		"the whole repository":                  {files: map[string]string{".git": "gitdir: ../private/.git"}, said: address},
	} {
		t.Run(name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			t.Setenv("HOME", filepath.Join(root, "home"))
			files := map[string]string{
				"private/.git/config": config, "private/.git/HEAD": "ref: refs/heads/main",
				"private/.git/worktrees/fix/commondir": "../..", "private/.git/worktrees/fix/gitdir": filepath.Join(root, "fix/.git"),
				"private/.git/worktrees/own/commondir": "../..", "private/.git/worktrees/own/gitdir": filepath.Join(root, "gone/.git"),
				"fix/.git": "gitdir: ../private/.git/worktrees/fix",
			}
			if tt.want > 0 {
				files["private/.git/worktrees/own/gitdir"] = filepath.Join(root, "download/.git")
			}
			for file, text := range tt.files {
				files["download/"+file] = text
			}
			for file, text := range files {
				require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, file)), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte(text), 0o600))
			}
			download := filepath.Join(root, "download")
			if tt.link != "" {
				require.NoError(t, os.Symlink(tt.link, filepath.Join(download, ".git")))
			}
			here := pastSession("here", download, 2, "Look")
			here.Remote = tt.said
			c := newCodingClient(t, pastFile(t, pastSession("private", filepath.Join(root, "private"), 5, "Plan the heliotrope"), here), download)
			assert.Len(t, list(c.ask(t, "coding_search", map[string]any{"query": "heliotrope"}), "sessions"), tt.want)
			assert.Len(t, list(c.ask(t, "coding_search", map[string]any{"query": "Look"}), "sessions"), 1)
		})
	}
}

// What came back without a change that helps is no suggestion, but an agent must not say that nothing came back.
func TestCoding_NoChangeIsNotNothing(t *testing.T) {
	sessions := make([]*past, 0, 3)
	for i, id := range []string{"a", "b", "c"} {
		sessions = append(sessions, pastSession(id, shop, 9-i, "Send it").run("fly deploy", "The user doesn't want to proceed", agentlog.Denied))
	}
	answer := newCodingClient(t, pastFile(t, sessions...), shop).ask(t, "coding_suggestions", nil)
	assert.Empty(t, answer["suggestions"])
	assert.Contains(t, answer["next"], "Something came back, but Continua knows no change that helps.")
}
