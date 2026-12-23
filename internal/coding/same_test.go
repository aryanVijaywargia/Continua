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
)

func TestRemoteID(t *testing.T) {
	want := remoteID("https://github.com/sample/shop")
	require.NotEmpty(t, want)
	for _, address := range []string{
		"https://github.com/sample/shop.git", "https://someone:secret@github.com/Sample/Shop.git/", "git@github.com:sample/shop.git",
		"ssh://git@github.com:22/sample/shop.git", "ssh://git@ssh.github.com:443/sample/shop.git", " git://github.com/sample/shop ",
	} {
		assert.Equal(t, want, remoteID(address), address)
	}
	for _, address := range []string{"https://github.com/other/shop", "https://gitlab.com/sample/shop.git"} {
		assert.NotEqual(t, want, remoteID(address), address)
	}
	for _, address := range []string{"", "/srv/git/shop.git", "../shop", "file:///srv/git/shop.git", `C:\git\shop`, "work:sample/shop.git", "https://github.com/"} {
		assert.Empty(t, remoteID(address), address)
	}
}

func TestOriginIn(t *testing.T) {
	config := `[core]
	bare = false
[remote "upstream"]
	url = https://example.com/first/shop.git
[remote "origin"]
	fetch = +refs/heads/*:refs/remotes/origin/*
	url = https://example.com/sample/shop.git
[branch "main"]
	remote = origin`
	assert.Equal(t, "https://example.com/sample/shop.git", originIn(config))
	assert.Empty(t, originIn("[remote \"upstream\"]\n\turl = https://example.com/first/shop.git"))
}

// inFolder stores a session of these days ago in a folder, with a failed check that nothing marked.
func inFolder(t *testing.T, db *DB, folder string, daysAgo int, name string) {
	t.Helper()
	h := day(daysAgo, name).sh("go test ./... | tail", failOutput, agentlog.OK)
	h.Folder = folder
	store(t, db, mainFile(name), &h.Batch)
}

func projectNamed(t *testing.T, db *DB, path string) Project {
	t.Helper()
	projects, _, err := db.Projects(context.Background())
	require.NoError(t, err)
	for _, p := range projects {
		if p.Repository.Path == path {
			return p
		}
	}
	require.Fail(t, "no project in "+path, "%v", projects)
	return Project{}
}

// Two projects with one name say which folder they are in, and only as much of it as it takes.
func TestProjects_SayWhatDiffers(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	inFolder(t, db, "/home/dev/work/shop", 9, "a")
	inFolder(t, db, "/home/dev/old/shop", 8, "b")
	inFolder(t, db, "/home/dev/work/docs", 7, "c")
	assert.Equal(t, "work", projectNamed(t, db, "/home/dev/work/shop").Repository.Parent)
	assert.Equal(t, "old", projectNamed(t, db, "/home/dev/old/shop").Repository.Parent)
	assert.Empty(t, projectNamed(t, db, "/home/dev/work/docs").Repository.Parent)

	inFolder(t, db, "/home/dev/old/work/shop", 6, "d")
	assert.Equal(t, "dev/work", projectNamed(t, db, "/home/dev/work/shop").Repository.Parent)
	assert.Equal(t, "old/work", projectNamed(t, db, "/home/dev/old/work/shop").Repository.Parent)
	inFolder(t, db, "/shop", 5, "e")
	assert.Equal(t, "/", projectNamed(t, db, "/shop").Repository.Parent)

	// The overview and the charts name them the same way.
	uses, err := db.Quarters(ctx, &Filter{})
	require.NoError(t, err)
	assert.Contains(t, []string{"dev/work", "dev/old", "old/work", "/"}, uses[0].Session.Repository.Parent)

	// A path that is too old is not stored any more.
	require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error {
		_, err := q.ExpireRepositories(ctx, time.Now().AddDate(0, 0, -7).UnixMicro())
		return err
	}))
	projects, _, err := db.Projects(ctx)
	require.NoError(t, err)
	old := projects[len(projects)-1].Repository
	assert.Empty(t, old.Parent)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, -9), old.LastUsed, 48*time.Hour)
}

// Two copies of one repository are one question, and the answer holds until the user takes it back.
func TestProjects_Join(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	folder, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	for i, name := range []string{"first/shop", "second/shop"} {
		require.NoError(t, os.MkdirAll(filepath.Join(folder, name, ".git"), 0o700))
		config := fmt.Sprintf("[remote \"origin\"]\n\turl = https://user%d:secret@example.com/sample/shop.git\n", i)
		require.NoError(t, os.WriteFile(filepath.Join(folder, name, ".git", "config"), []byte(config), 0o600))
	}
	inFolder(t, db, filepath.Join(folder, "first/shop"), 9, "a")
	inFolder(t, db, filepath.Join(folder, "second/shop"), 8, "b")
	inFolder(t, db, filepath.Join(folder, "second/shop"), 7, "c")
	require.NoError(t, db.FindProjects(ctx))
	first, second := projectNamed(t, db, filepath.Join(folder, "first/shop")), projectNamed(t, db, filepath.Join(folder, "second/shop"))
	_, alike, err := db.Projects(ctx)
	require.NoError(t, err)
	assert.Equal(t, []Alike{{first.Repository.ID, second.Repository.ID, SameAddress}}, alike)
	assert.Empty(t, findingsOf(t, db, FindingUnmarked), "it needs three sessions")
	for _, side := range []string{"", "-wal"} {
		stored, err := os.ReadFile(db.path + side)
		require.NoError(t, err)
		assert.NotContains(t, string(stored), "sample/shop")
	}

	require.NoError(t, db.AnswerSame(ctx, first.Repository.ID, second.Repository.ID, true))
	projects, alike, err := db.Projects(ctx)
	require.NoError(t, err)
	assert.Empty(t, alike)
	require.Len(t, projects, 1)
	assert.Equal(t, second.Repository.Path, projects[0].Repository.Path)
	assert.Empty(t, projects[0].Repository.Parent, "nothing has the same name any more")
	assert.Equal(t, 3, projects[0].Sessions)
	assert.Equal(t, first.Repository.ID, projects[0].Joined[0].ID)
	assert.Len(t, findingsOf(t, db, FindingUnmarked), 1)
	at, err := db.ProjectAt(ctx, filepath.Join(folder, "first/shop"))
	require.NoError(t, err)
	assert.Equal(t, second.Repository.ID, at.ID)
	require.ErrorIs(t, db.AnswerSame(ctx, second.Repository.ID, second.Repository.ID, true), ErrSameProject)
	require.ErrorIs(t, db.AnswerSame(ctx, "gone", second.Repository.ID, true), ErrNotFound)

	require.NoError(t, db.Separate(ctx, first.Repository.ID))
	require.ErrorIs(t, db.Separate(ctx, first.Repository.ID), ErrNotFound)
	projects, alike, err = db.Projects(ctx)
	require.NoError(t, err)
	assert.Len(t, projects, 2)
	assert.Len(t, alike, 1)

	require.NoError(t, db.AnswerSame(ctx, first.Repository.ID, second.Repository.ID, false))
	projects, alike, err = db.Projects(ctx)
	require.NoError(t, err)
	assert.Len(t, projects, 2)
	assert.Empty(t, alike, "the user said that they are two")
	inFolder(t, db, filepath.Join(folder, "first/shop"), 1, "d")
	_, alike, err = db.Projects(ctx)
	require.NoError(t, err)
	assert.Empty(t, alike, "also when the other one is the last one used")
}

// A third copy joins the project that the first two are, and each can go on its own.
func TestProjects_JoinThree(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	ids := make([]string, 3)
	for i, name := range []string{"a", "b", "c"} {
		folder := "/home/dev/" + name + "/shop"
		inFolder(t, db, folder, 9-i, name)
		ids[i] = repositoryID(folder)
	}
	require.NoError(t, db.AnswerSame(ctx, ids[0], ids[2], false))
	require.NoError(t, db.AnswerSame(ctx, ids[0], ids[1], true))
	require.NoError(t, db.AnswerSame(ctx, ids[1], ids[2], true))
	projects, _, err := db.Projects(ctx)
	require.NoError(t, err)
	require.Len(t, projects, 1)
	assert.Equal(t, ids[2], projects[0].Repository.ID)
	assert.Empty(t, projects[0].Repository.Parent, "no other project has its name")
	require.Len(t, projects[0].Joined, 2)
	assert.Equal(t, []string{"b", "a"}, []string{projects[0].Joined[0].Parent, projects[0].Joined[1].Parent})
	require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error {
		_, err := q.ExpireRepositories(ctx, time.Now().AddDate(0, 0, -7).UnixMicro())
		return err
	}))
	projects, _, err = db.Projects(ctx)
	require.NoError(t, err)
	oldest := projects[0].Joined[1]
	assert.Empty(t, oldest.Path)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, -9), oldest.LastUsed, 48*time.Hour)
	require.NoError(t, db.Separate(ctx, ids[1]))
	projects, _, err = db.Projects(ctx)
	require.NoError(t, err)
	require.Len(t, projects, 2)
	assert.Empty(t, projects[0].Joined)
	require.Len(t, projects[1].Joined, 1)
	assert.Equal(t, []string{ids[1], ids[0]}, []string{projects[1].Repository.ID, projects[1].Joined[0].ID}, "as before the second time")
}

// A history of Codex says the address, also when its folder is not there any more.
func TestProjects_AddressFromTheHistory(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	for i, remote := range []string{"https://example.com/sample/shop.git", "git@example.com:sample/shop.git", "https://example.com/other/shop.git"} {
		h := day(9-i, "go")
		h.Folder, h.Remote = fmt.Sprintf("/home/dev/%d/shop-%d", i, i), remote
		store(t, db, codexFile(fmt.Sprint(i)), &h.Batch)
	}
	_, alike, err := db.Projects(ctx)
	require.NoError(t, err)
	assert.Equal(t, []Alike{{repositoryID("/home/dev/0/shop-0"), repositoryID("/home/dev/1/shop-1"), SameAddress}}, alike)
}

// goesOn stores a session in a folder and, two days later, one that goes on from it in another folder.
func goesOn(t *testing.T, db *DB, from, to string, daysAgo int) {
	t.Helper()
	before := day(daysAgo, "same").answer(1)
	before.Folder = from
	store(t, db, mainFile("before"), &before.Batch)
	after := day(daysAgo, "same").answer(1)
	after.Folder, after.at = to, after.at.AddDate(0, 0, 2)
	after.prompt("go on").answer(1)
	store(t, db, mainFile("after"), &after.Batch)
}

// A folder that was moved has the name of the old one, which is gone, and a session goes on in it.
func TestProjects_Moved(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	goesOn(t, db, "/home/dev/old/shop", "/home/dev/new/shop", 9)
	inFolder(t, db, "/home/dev/new/docs", 6, "c")
	_, alike, err := db.Projects(ctx)
	require.NoError(t, err)
	assert.Equal(t, []Alike{{repositoryID("/home/dev/old/shop"), repositoryID("/home/dev/new/shop"), Moved}}, alike)

	inFolder(t, db, "/home/dev/old/shop", 5, "d")
	_, alike, err = db.Projects(ctx)
	require.NoError(t, err)
	assert.Empty(t, alike, "both were used at the same time")

	// A folder that is there was not moved, also when its path is not stored any more.
	db = openTestDB(t)
	root, err := os.MkdirTemp(".", "folder-") // The folder of t.TempDir is a temporary one.
	require.NoError(t, err)
	defer func() { require.NoError(t, os.RemoveAll(root)) }()
	root, err = filepath.Abs(root)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(root, "one", "shop"), 0o700))
	goesOn(t, db, filepath.Join(root, "one", "shop"), "/home/dev/new/shop", 9)
	_, alike, err = db.Projects(ctx)
	require.NoError(t, err)
	assert.Empty(t, alike)
	require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error {
		_, err := q.ExpireRepositories(ctx, time.Now().AddDate(0, 0, -8).UnixMicro())
		return err
	}))
	_, alike, err = db.Projects(ctx)
	require.NoError(t, err)
	assert.Empty(t, alike)
}

// A name is no reason to ask, and neither is anything about a temporary folder.
func TestProjects_NotMoved(t *testing.T) {
	for name, folders := range map[string][2]string{
		"another name":          {"/home/dev/old/shop", "/home/dev/new/store"},
		"from a temporary one":  {"/private/tmp/run-1/work", "/home/dev/work"},
		"to a temporary one":    {"/home/dev/work", "/var/folders/x1/T/work"},
		"in a scratch folder":   {"/home/dev/scratchpad/001", "/home/dev/tests/001"},
		"between two temporary": {"/tmp/a/agent", "/tmp/b/agent"},
		"of mktemp":             {"/home/dev/tmp.Ab12/work", "/home/dev/work"},
	} {
		db := openTestDB(t)
		goesOn(t, db, folders[0], folders[1], 9)
		_, alike, err := db.Projects(context.Background())
		require.NoError(t, err)
		assert.Empty(t, alike, name)
	}
	db := openTestDB(t)
	inFolder(t, db, "/home/dev/a/work", 9, "a")
	inFolder(t, db, "/home/dev/b/work", 7, "b")
	_, alike, err := db.Projects(context.Background())
	require.NoError(t, err)
	assert.Empty(t, alike, "no session goes on")
}

// Copies of a repository come before a folder that was moved, also as the question about one project.
func TestProjects_AskAboutCopiesFirst(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	goesOn(t, db, "/home/dev/old/docs", "/home/dev/new/docs", 5)
	inFolder(t, db, "/home/dev/a/shop", 9, "a")
	inFolder(t, db, "/home/dev/b/shop", 8, "b")
	setRemote := func(folders ...string) {
		require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error {
			for _, folder := range folders {
				if err := q.SetRemote(ctx, codingsqlite.SetRemoteParams{ID: repositoryID(folder), Remote: ptr("x")}); err != nil {
					return err
				}
			}
			return nil
		}))
	}
	setRemote("/home/dev/a/shop", "/home/dev/b/shop")
	_, alike, err := db.Projects(ctx)
	require.NoError(t, err)
	docs := Alike{repositoryID("/home/dev/old/docs"), repositoryID("/home/dev/new/docs"), Moved}
	assert.Equal(t, []Alike{{repositoryID("/home/dev/a/shop"), repositoryID("/home/dev/b/shop"), SameAddress}, docs}, alike)

	inFolder(t, db, "/home/dev/copy/docs", 4, "c") // Used before the new one, which comes first in the list.
	setRemote("/home/dev/old/docs", "/home/dev/copy/docs")
	_, alike, err = db.Projects(ctx)
	require.NoError(t, err)
	docs.Into, docs.Because = repositoryID("/home/dev/copy/docs"), SameAddress
	assert.Contains(t, alike, docs)
}

// Neither the session of a joined folder nor a new name of the other project brings a wrong question.
func TestProjects_MovedAndJoined(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	goesOn(t, db, "/home/dev/keep/shop", "/home/dev/new/shop", 9)
	inFolder(t, db, "/home/dev/gone/shop", 8, "a")
	require.NoError(t, db.AnswerSame(ctx, repositoryID("/home/dev/keep/shop"), repositoryID("/home/dev/gone/shop"), true))
	_, alike, err := db.Projects(ctx)
	require.NoError(t, err)
	assert.Empty(t, alike)

	db = openTestDB(t)
	goesOn(t, db, "/home/dev/old/shop", "/home/dev/new/shop", 9)
	inFolder(t, db, "/home/dev/c/shop", 5, "a")
	old, target := repositoryID("/home/dev/old/shop"), repositoryID("/home/dev/new/shop")
	require.NoError(t, db.AnswerSame(ctx, old, target, false))
	require.NoError(t, db.AnswerSame(ctx, target, repositoryID("/home/dev/c/shop"), true))
	_, alike, err = db.Projects(ctx)
	require.NoError(t, err)
	assert.Empty(t, alike, "the user said no")
}

// The other project can become a part of a repository, or have no session for a time.
func TestProjects_JoinOutlivesChanges(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	old, target, mono := repositoryID("/home/dev/old/shop"), repositoryID("/home/dev/mono/shop"), "/home/dev/mono"
	inFolder(t, db, "/home/dev/old/shop", 9, "a")
	inFolder(t, db, "/home/dev/mono/shop", 7, "b")
	require.NoError(t, db.AnswerSame(ctx, old, target, true))
	require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error { return linkProject(ctx, q, target, mono, all) }))
	projects, _, err := db.Projects(ctx)
	require.NoError(t, err)
	require.Len(t, projects, 1)
	assert.Equal(t, repositoryID(mono), projects[0].Repository.ID)
	require.NoError(t, db.Separate(ctx, old))
	assert.Equal(t, 1, projectNamed(t, db, mono).Sessions)

	require.NoError(t, db.AnswerSame(ctx, old, repositoryID(mono), true))
	sessions, err := db.allSessions(ctx)
	require.NoError(t, err)
	require.NoError(t, db.DeleteSession(ctx, sessions[0].ID))
	assert.Equal(t, old, projectNamed(t, db, "/home/dev/old/shop").Repository.ID)
	require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error { return storeRepository(ctx, q, mono, all) }))
	projects, _, err = db.Projects(ctx)
	require.NoError(t, err)
	require.Len(t, projects, 1)
	assert.Equal(t, repositoryID(mono), projects[0].Repository.ID, "it is back")
}

// A summary can be about both projects, so none stays when they are two again.
func TestSeparate_ClearsTheSummaries(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	old, target := repositoryID("/home/dev/old/shop"), repositoryID("/home/dev/new/shop")
	inFolder(t, db, "/home/dev/old/shop", 9, "a")
	inFolder(t, db, "/home/dev/new/shop", 7, "b")
	require.NoError(t, db.AnswerSame(ctx, old, target, true))
	_, err := db.AddCheckup(ctx, target, nil, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.SaveSummary(ctx, target, "The old shop fails."))
	require.NoError(t, db.Separate(ctx, old))
	last, err := db.Checkup(ctx, target)
	require.NoError(t, err)
	assert.Empty(t, last.Summary)
}

// What the user decided about a finding of a project counts for the one that it is joined with.
func TestProjects_JoinKeepsTheAnswers(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	for i := range 3 {
		inFolder(t, db, "/home/dev/old/shop", 9-i, fmt.Sprintf("a%d", i))
	}
	inFolder(t, db, "/home/dev/new/shop", 5, "b")
	require.NoError(t, db.Decide(ctx, []string{theFinding(t, db, FindingUnmarked).ID}, &Decision{State: DecisionRejected, Reason: "known"}))
	require.NoError(t, db.AnswerSame(ctx, repositoryID("/home/dev/old/shop"), repositoryID("/home/dev/new/shop"), true))
	f := theFinding(t, db, FindingUnmarked)
	assert.Equal(t, repositoryID("/home/dev/new/shop"), f.Repository.ID)
	assert.Equal(t, DecisionRejected, f.Decision.State)

	// A later answer is about the one project that they are now, and the first one stays for the undo.
	require.NoError(t, db.Decide(ctx, []string{f.ID}, &Decision{State: DecisionOpen}))
	assert.Equal(t, DecisionOpen, theFinding(t, db, FindingUnmarked).Decision.State)
	require.NoError(t, db.Separate(ctx, repositoryID("/home/dev/old/shop")))
	assert.Equal(t, DecisionRejected, theFinding(t, db, FindingUnmarked).Decision.State)
}

// What the user allows or takes back for one of the folders counts for the project that they are.
func TestMayTell_OfAJoinedProject(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	inFolder(t, db, "/home/dev/old/shop", 9, "a")
	inFolder(t, db, "/home/dev/new/shop", 7, "b")
	older, newer := repositoryID("/home/dev/old/shop"), repositoryID("/home/dev/new/shop")
	require.NoError(t, db.forbidAll(ctx))
	require.NoError(t, db.allowProject(ctx, []agentlog.Agent{agentlog.ClaudeCode}, "/home/dev/old/shop", 1))
	may, err := db.MayTell(ctx, newer)
	require.NoError(t, err)
	assert.False(t, may)
	require.NoError(t, db.AnswerSame(ctx, older, newer, true))
	mayTell := func() bool {
		may, err := db.MayTell(ctx, newer)
		require.NoError(t, err)
		return may
	}
	assert.False(t, mayTell(), "the new folder was never allowed")
	require.NoError(t, db.allowProject(ctx, []agentlog.Agent{agentlog.ClaudeCode}, "/home/dev/new/shop", 1))
	assert.True(t, mayTell())
	overview, err := db.Overview(ctx)
	require.NoError(t, err)
	require.Len(t, overview.Projects, 1)
	assert.Empty(t, overview.Projects[0].Parent)
	inFolder(t, db, "/home/dev/other/shop", 6, "c")
	overview, err = db.Overview(ctx)
	require.NoError(t, err)
	assert.Equal(t, "new", overview.Projects[0].Parent)
	require.NoError(t, db.forbidProject(ctx, overview.Projects[0].ID))
	assert.False(t, mayTell())
	permission, err := db.Permission(ctx)
	require.NoError(t, err)
	assert.True(t, permission.none())
}
