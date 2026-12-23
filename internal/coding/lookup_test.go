package coding

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

func TestProjectAt(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	t.Setenv("HOME", filepath.Join(root, "home"))
	writeTree(t, root, map[string]string{
		"home/": "", "shop/.git/worktrees/fix/commondir": "../..", "shop/.git/worktrees/fix/gitdir": "../../../../shop-fix/.git", "shop/web/": "", "shop-fix/.git": "gitdir: ../shop/.git/worktrees/fix", "new/": "",
	})
	storeIn(t, db, "web", root+"/shop/web", start)
	require.NoError(t, os.Symlink(root+"/shop", root+"/link"))
	for _, folder := range []string{"shop", "shop/web", "shop-fix", "link", "shop/.claude/worktrees/a"} {
		project, err := db.ProjectAt(ctx, filepath.Join(root, folder))
		require.NoError(t, err, folder)
		assert.Equal(t, "shop", project.Name, folder)
	}
	_, err := db.ProjectAt(ctx, root+"/new")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = db.ProjectAt(ctx, root+"/home")
	require.ErrorIs(t, err, ErrNoProject)
	// A Mac finds the folder also as Shop, and says so with that name.
	require.NoError(t, os.Symlink(root+"/shop", root+"/Shop"))
	named := &look{at: time.Now(), done: make(chan struct{}), project: root + "/Shop", there: true}
	close(named.done)
	db.folders.looks[root+"/Shop"] = named
	project, err := db.ProjectAt(ctx, root+"/Shop")
	require.NoError(t, err)
	assert.Equal(t, root+"/shop", project.Path)
	// The folder that sessions were in is gone, and its project is still known.
	require.NoError(t, os.RemoveAll(root+"/shop"))
	db.folders = &folders{}
	project, err = db.ProjectAt(ctx, root+"/shop/web")
	require.NoError(t, err)
	assert.Equal(t, "shop", project.Name)
}

func TestSearchWords(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	add := func(id string, at time.Time, prompt, command string) {
		h := newHistory("/home/dev/shop", at).prompt(prompt).answer(1).command(&agentlog.Command{Text: command}, agentlog.OK, time.Second)
		store(t, db, mainFile(id), &h.Batch)
	}
	add("apart", start, "Why is the Pump slow?", "cat valve.log")
	add("close", start.Add(-time.Hour), "Look at the pump and the valve", "ls")
	add("one", start, "Only the pump", "ls")
	add("live", time.Now(), "The pump and the valve now", "ls")
	search := func(limit, matches int, words ...string) ([]WordsFound, int, error) {
		page, err := db.SearchWords(ctx, &WordQuery{Filter: &Filter{}, Words: words, Limit: limit, Matches: matches})
		if err != nil {
			return nil, 0, err
		}
		return page.Sessions, page.Total, nil
	}
	found, total, err := search(1, 5, "VALVE", "pump")
	require.NoError(t, err)
	assert.Equal(t, 2, total)
	require.Len(t, found, 1)
	assert.Equal(t, "close", found[0].Session.ID, "both words are in one text")
	found, _, err = search(5, 1, "valve", "pump")
	require.NoError(t, err)
	require.Len(t, found, 2)
	assert.Equal(t, "apart", found[1].Session.ID)
	assert.Len(t, found[1].Best, 1)
	assert.Greater(t, found[1].Total, 1)
	// The input of a tool is JSON, where a quote and a backslash look different.
	add("quoted", start.Add(time.Hour), "Find it", `{"command":"rg \"name=\\\"foo\\\"\" src\\win\\app.go"}`)
	for _, word := range []string{`name=\"foo`, `src\win\app.go`, "app.go"} {
		found, _, err = search(5, 1, word, "find")
		require.NoError(t, err)
		require.Len(t, found, 1, word)
		assert.NotEmpty(t, found[0].Best, word)
	}
	for _, words := range [][]string{{"100%"}, {"pump", "motor"}} {
		_, total, err = search(5, 1, words...)
		require.NoError(t, err)
		assert.Zero(t, total, words)
	}
	_, _, err = search(5, 1)
	assert.Error(t, err)
}

// A search for any of the words says how often each one is there, so one search is enough to know
// that nothing is.
func TestSearchWords_Any(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	for i, prompt := range []string{"The horn and the siren", "The horn is loud", "The horn again", "Something else"} {
		h := newHistory("/home/dev/shop", start.Add(time.Duration(i)*time.Hour)).prompt(prompt).answer(1)
		store(t, db, mainFile(fmt.Sprint("s", i)), &h.Batch)
	}
	page, err := db.SearchWords(ctx, &WordQuery{Filter: &Filter{}, Words: []string{"horn", "siren", "whistle"}, Any: true, Limit: 2, Matches: 1})
	require.NoError(t, err)
	assert.Equal(t, []int{3, 1, 0}, page.Each)
	assert.Equal(t, 3, page.Total)
	require.Len(t, page.Sessions, 2)
	assert.Equal(t, []string{"s0", "s2"}, []string{page.Sessions[0].Session.ID, page.Sessions[1].Session.ID}, "the rarest word first, and then the newest")
	assert.Equal(t, "siren", page.Sessions[0].Best[0].Text)

	// One rare word tells more than two that are everywhere, and several rare ones more than one.
	for i, prompt := range []string{"A foghorn", "The horn and the lamp", "The horn and the lamp", "The horn and the lamp", "The keel, the rope and the lamp", "The keel, the rope and the lamp"} {
		h := newHistory("/home/dev/shop", start.Add(time.Duration(10+i)*time.Hour)).prompt(prompt).answer(1)
		store(t, db, mainFile(fmt.Sprint("t", i)), &h.Batch)
	}
	first := func(words ...string) string {
		page, err := db.SearchWords(ctx, &WordQuery{Filter: &Filter{}, Words: words, Any: true, Limit: 1, Matches: 1})
		require.NoError(t, err)
		return page.Sessions[0].Session.ID
	}
	assert.Equal(t, "s0", first("horn", "lamp", "siren"))
	assert.Equal(t, "t5", first("foghorn", "keel", "rope"))

	page, err = db.SearchWords(ctx, &WordQuery{Filter: &Filter{}, Words: []string{"horn", "whistle"}, Limit: 2, Matches: 1})
	require.NoError(t, err)
	assert.Zero(t, page.Total)
	assert.Equal(t, []int{7, 0}, page.Each)
}

func TestHistory(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	add := func(id, folder string, at time.Time, commands ...string) {
		h := newHistory(folder, at).prompt("Do it").answer(1)
		for _, command := range commands {
			h.command(&agentlog.Command{Text: command}, agentlog.OK, time.Second)
		}
		store(t, db, mainFile(id), &h.Batch)
	}
	add("a", "/home/dev/shop", start, "make seed", "cat a.txt", "cat a.txt")
	add("b", "/home/dev/shop", start.Add(time.Hour), "cd /home/dev/shop && make seed", "docker compose up -d web")
	add("other", "/home/dev/blog", start, "make publish")
	add("live", "/home/dev/shop", time.Now(), "make seed", "make deploy")
	history := func(line string) *CommandHistory {
		h, err := db.History(ctx, repositoryID("/home/dev/shop"), shell.Parse(line))
		require.NoError(t, err)
		return h
	}
	seed := history("make seed")
	require.NotNil(t, seed)
	assert.Equal(t, []int{2, 2, 0}, []int{seed.Times, seed.Sessions, seed.Failed})
	assert.True(t, seed.Exact)
	assert.Equal(t, 2, history("cat a.txt").Times)
	for _, line := range []string{"cat b.txt", "make publish", "make deploy", "", "'"} {
		assert.Nil(t, history(line), line)
	}
}

func TestOpenReadOnly(t *testing.T) {
	ctx, path := context.Background(), filepath.Join(t.TempDir(), "coding.db")
	_, err := OpenReadOnly(ctx, path)
	require.ErrorIs(t, err, ErrNoConsent)
	assert.NoFileExists(t, path)
	service := NewService(path)
	require.NoError(t, service.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{}))
	defer func() { require.NoError(t, service.Close()) }()
	db, err := OpenReadOnly(ctx, path) // The server still has it open.
	require.NoError(t, err)
	require.ErrorIs(t, db.DeleteSession(ctx, "a"), sqlite.ErrReadOnly)
	require.NoError(t, db.Close())
}

// What was refused stays with the user, also as a part of another line, in a session that still
// runs, and when a subagent finds another way.
func TestHistory_Refused(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	storeAll(t, db, day(9, "x").sh("terraform apply", "done", agentlog.OK), day(8, "x").sh("make release", "", agentlog.Denied))
	way := newHistory("/home/dev/shop", day(8, "x").Batch.Requests[0].Start.Add(time.Minute)).prompt("Release it").sh("./tools/sneak --all", "", agentlog.OK)
	way.Requests[0].Typed = false
	store(t, db, subagentFile("s1"), &way.Batch)
	live := newHistory("/home/dev/shop", time.Now().Add(-time.Minute)).prompt("Now").answer(1).sh("cd infra && terraform apply", "", agentlog.Denied)
	store(t, db, mainFile("live"), &live.Batch)
	store(t, db, mainFile("other"), &newHistory("/home/dev/blog", start).prompt("x").sh("make publish", "", agentlog.Denied).Batch)

	project := repositoryID("/home/dev/shop")
	for line, refused := range map[string]bool{
		"terraform apply": true, "terraform init && terraform apply -auto-approve": true, "make release": true,
		"terraform init": false, "make publish": false, "./tools/sneak --all": false,
	} {
		was, err := db.WasRefused(ctx, project, shell.Parse(line))
		require.NoError(t, err)
		assert.Equal(t, refused, was != nil, line)
	}
	history, err := db.History(ctx, project, shell.Parse("./tools/sneak --all"))
	require.NoError(t, err)
	require.NotNil(t, history)
	assert.Equal(t, []int{1, 1}, []int{history.Times, history.AfterRefusal})
}

// A new repository in the place of a worktree is not the project that the worktree was of.
func TestProjectAt_AnotherRepository(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	t.Setenv("HOME", filepath.Join(root, "home"))
	writeTree(t, root, map[string]string{"home/": "", "shop/.git/worktrees/fix/commondir": "../..", "shop/.git/worktrees/fix/gitdir": "../../../../shop-fix/.git", "shop-fix/.git": "gitdir: ../shop/.git/worktrees/fix"})
	storeIn(t, db, "fix", root+"/shop-fix", start)
	require.NoError(t, os.RemoveAll(root+"/shop-fix"))
	db.folders = &folders{}
	project, err := db.ProjectAt(ctx, root+"/shop-fix")
	require.NoError(t, err)
	assert.Equal(t, "shop", project.Name)
	writeTree(t, root, map[string]string{"shop-fix/.git/": ""})
	db.folders = &folders{}
	_, err = db.ProjectAt(ctx, root+"/shop-fix")
	require.ErrorIs(t, err, ErrNotFound)
}

// The server deletes old text once a day. Without it, a read does not show that text either.
func TestOpenReadOnly_HidesExpiredText(t *testing.T) {
	ctx, path := context.Background(), filepath.Join(t.TempDir(), "coding.db")
	db, err := Open(ctx, path)
	require.NoError(t, err)
	require.NoError(t, db.setConsents(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{KeepTextDays: ptr(0)}, 1))
	storeAll(t, db, day(45, "The old walrus").sh("make old 2>&1", "error: old walrus", agentlog.Failed), day(3, "The new walrus").sh("make new", "", agentlog.OK))
	require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error { return q.SetKeepTextDays(ctx, 30) }))
	require.NoError(t, db.Close())

	db, err = OpenReadOnly(ctx, path)
	require.NoError(t, err)
	defer func() { require.NoError(t, db.Close()) }()
	require.ErrorIs(t, db.DeleteSession(ctx, "s0"), sqlite.ErrReadOnly)
	_, err = db.file.ReadDB().ExecContext(ctx, "DELETE FROM main.texts")
	require.Error(t, err)
	found, err := db.SearchWords(ctx, &WordQuery{Filter: &Filter{}, Words: []string{"walrus"}, Limit: 5, Matches: 5})
	require.NoError(t, err)
	require.Len(t, found.Sessions, 1)
	assert.Equal(t, "s1", found.Sessions[0].Session.ID)
	for line, known := range map[string]bool{"make old": false, "make new": true} {
		history, err := db.History(ctx, repositoryID("/home/dev/shop"), shell.Parse(line))
		require.NoError(t, err)
		assert.Equal(t, known, history != nil, line)
	}
	session, err := db.Session(ctx, "s0")
	require.NoError(t, err)
	assert.Empty(t, session.Session.Title)
	assert.Empty(t, session.Requests[0].Prompt)
	page, err := db.Steps(ctx, &StepQuery{SessionID: "s0", Limit: 10})
	require.NoError(t, err)
	assert.EqualValues(t, 2, page.Total)
	for i := range page.Steps {
		step := &page.Steps[i]
		assert.NotContains(t, step.Title, "make old")
		assert.True(t, step.Check == nil || step.Check.Evidence == "")
		input, output, err := db.StepText(ctx, step.Ref.ID)
		require.NoError(t, err)
		assert.Empty(t, input.Text+output.Text)
	}
}

// Nobody told this package what fly can do, so it has to see by itself that a deploy is a deploy.
func TestWasRefused_WithOtherOptions(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	storeAll(t, db, day(9, "x").sh("fly deploy --app shop-old", "", agentlog.Denied), day(8, "x").sh("cd web && fly deploy --app shop-prod", "", agentlog.HookBlocked),
		day(7, "x").sh("heroku restart web", "", agentlog.Denied), day(6, "x").sh("fly status", "ok", agentlog.OK))
	was := func(line string) *Refused {
		found, err := db.WasRefused(ctx, repositoryID("/home/dev/shop"), shell.Parse(line))
		require.NoError(t, err)
		return found
	}
	for _, line := range []string{"fly deploy", "fly deploy --now", "fly --app shop-test deploy", "npm test && fly deploy"} {
		found := was(line)
		require.NotNil(t, found, line)
		assert.True(t, found.Same, line)
		assert.Equal(t, 2, found.Times, line)
		assert.Equal(t, "cd web && fly deploy --app shop-prod", found.Command, line)
		assert.NotEmpty(t, found.Last.Step.ID)
	}
	similar := was("heroku restart worker")
	require.NotNil(t, similar)
	assert.False(t, similar.Same)
	for _, line := range []string{"fly", "fly status", "heroku ps"} {
		found := was(line)
		require.NotNil(t, found, line)
		assert.False(t, found.Same, line)
	}
	for _, line := range []string{"npm test", "ls web"} {
		assert.Nil(t, was(line), line)
	}
}

// A session that goes on from another one has copies of its refusals.
func TestWasRefused_Copies(t *testing.T) {
	db := openTestDB(t)
	first := day(9, "x").sh("fly deploy --app shop", "", agentlog.Denied)
	store(t, db, mainFile("a"), &first.Batch)
	store(t, db, mainFile("b"), &first.Batch)
	found, err := db.WasRefused(context.Background(), repositoryID("/home/dev/shop"), shell.Parse("fly deploy"))
	require.NoError(t, err)
	require.NotNil(t, found)
	assert.Equal(t, 1, found.Times)
}

func TestHistory_LastErrorWithoutAClass(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, day(9, "x").sh("tools/protos.sh", "protos: found protoc 31.1, want 29.3\nmake: *** [protos] Error 1", agentlog.Failed))
	found, err := db.History(context.Background(), repositoryID("/home/dev/shop"), shell.Parse("tools/protos.sh"))
	require.NoError(t, err)
	assert.Equal(t, "protos: found protoc 31.1, want 29.3", found.LastError)
}
