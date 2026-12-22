package mcpserver_test

import (
	"context"
	"fmt"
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

const shop = "/home/dev/shop"

// A session can go on in the folder of another project, with a copy of what was before. No text of
// that part is in an answer, whichever of the two went on first.
func TestCoding_CopyInAnotherProject(t *testing.T) {
	for name, originGoesOn := range map[string]bool{"only the copy goes on": false, "the original goes on later": true} {
		origin := pastSession("origin", "/home/dev/other", 9, "Plan the heliotrope").run("make heliotrope", "heliotrope", agentlog.Failed)
		origin.add(&agentlog.Step{Kind: agentlog.Tool, Name: "mcp__heliotrope__find", Mark: agentlog.OK})
		origin.Texts = append(origin.Texts, agentlog.Text{Role: agentlog.Title, At: origin.at, Text: "The heliotrope"})
		origin.Listed = []agentlog.Extension{{Kind: agentlog.Skill, Name: "heliotrope-skill"}}
		fork := *origin
		fork.id, fork.Folder, fork.at = "fork", shop, origin.at.AddDate(0, 0, 1)
		fork.Requests, fork.Steps = slices.Clone(fork.Requests), slices.Clone(fork.Steps)
		fork.Commands, fork.Texts = slices.Clone(fork.Commands), slices.Clone(fork.Texts)
		fork.ask("Now the cart").run("make cart", "done", agentlog.OK)
		if originGoesOn {
			origin.at = origin.at.AddDate(0, 0, 3)
			origin.ask("And the roses").run("make roses", "", agentlog.OK)
		}
		// One without a copy has the tools of the project.
		own := pastSession("own", shop, 5, "Look").run("make cart", "done", agentlog.OK)
		c := newCodingClient(t, pastFile(t, origin, &fork, own), shop)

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
		assert.NotContains(t, strings.Join(c.said, "\n"), "heliotrope", name)
	}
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
