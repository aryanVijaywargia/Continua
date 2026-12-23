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
	projects, err := db.Projects(context.Background())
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
	projects, err := db.Projects(ctx)
	require.NoError(t, err)
	old := projects[len(projects)-1].Repository
	assert.Empty(t, old.Parent)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, -9), old.LastUsed, 48*time.Hour)
}

// writeRepository makes a repository with this address, and returns its folder.
func writeRepository(t *testing.T, folder, address string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(folder, ".git"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(folder, ".git", "config"), []byte("[remote \"origin\"]\n\turl = "+address+"\n"), 0o600))
	return folder
}

// Two copies of one repository are one project without a question, until the user separates them.
func TestProjects_Join(t *testing.T) {
	db, ctx, folder := openTestDB(t), context.Background(), realTempDir(t)
	first := writeRepository(t, filepath.Join(folder, "first/shop"), "https://user1:secret@example.com/sample/shop.git")
	second := writeRepository(t, filepath.Join(folder, "second/shop"), "https://user2:secret@example.com/sample/shop.git")
	fork := writeRepository(t, filepath.Join(folder, "fork/shop"), "https://example.com/other/shop.git")
	inFolder(t, db, first, 9, "a")
	inFolder(t, db, second, 8, "b")
	inFolder(t, db, second, 7, "c")
	inFolder(t, db, fork, 6, "d")
	for _, side := range []string{"", "-wal"} {
		stored, err := os.ReadFile(db.path + side)
		require.NoError(t, err)
		assert.NotContains(t, string(stored), "sample/shop")
	}
	projects, err := db.Projects(ctx)
	require.NoError(t, err)
	require.Len(t, projects, 2)
	assert.Equal(t, fork, projects[0].Repository.Path)
	shop := projects[1]
	assert.Equal(t, 3, shop.Sessions)
	require.Len(t, shop.Joined, 1)
	assert.ElementsMatch(t, []string{first, second}, []string{shop.Repository.Path, shop.Joined[0].Path})
	assert.Len(t, findingsOf(t, db, FindingUnmarked), 1, "it needs three sessions")
	at, err := db.ProjectAt(ctx, shop.Joined[0].Path)
	require.NoError(t, err)
	assert.Equal(t, shop.Repository.ID, at.ID)
	sessions, err := db.allSessions(ctx)
	require.NoError(t, err)
	assert.Nil(t, sessions[0].Folder, "the fork has only one folder")
	assert.Equal(t, []string{"second", "second", "first"}, []string{sessions[1].Folder.Parent, sessions[2].Folder.Parent, sessions[3].Folder.Parent})
	require.ErrorIs(t, db.AnswerSame(ctx, shop.Repository.ID, shop.Repository.ID, true), ErrSameProject)
	require.ErrorIs(t, db.AnswerSame(ctx, "gone", shop.Repository.ID, true), ErrNotFound)

	alone := shop.Joined[0].ID
	require.NoError(t, db.Separate(ctx, alone))
	require.ErrorIs(t, db.Separate(ctx, alone), ErrNotFound)
	inFolder(t, db, first, 1, "e")
	require.NoError(t, db.FindProjects(ctx))
	projects, err = db.Projects(ctx)
	require.NoError(t, err)
	assert.Len(t, projects, 3, "the user said that they are two")

	require.NoError(t, db.AnswerSame(ctx, alone, shop.Repository.ID, true))
	projects, err = db.Projects(ctx)
	require.NoError(t, err)
	assert.Len(t, projects, 2)
}

// A copy that the user separated stays apart from all others, and they stay together.
func TestProjects_SeparateOneOfThree(t *testing.T) {
	db, ctx, folder := openTestDB(t), context.Background(), realTempDir(t)
	for i, name := range []string{"a", "b", "c"} {
		inFolder(t, db, writeRepository(t, filepath.Join(folder, name), "https://example.com/sample/shop.git"), 9-i, name)
	}
	projects, err := db.Projects(ctx)
	require.NoError(t, err)
	require.Len(t, projects, 1)
	require.Len(t, projects[0].Joined, 2)
	alone, root := projects[0].Joined[0].ID, projects[0].Repository.ID
	require.NoError(t, db.Separate(ctx, alone))
	inFolder(t, db, writeRepository(t, filepath.Join(folder, "d"), "https://example.com/sample/shop.git"), 1, "d")
	sizes := func() map[string]int {
		projects, err := db.Projects(ctx)
		require.NoError(t, err)
		sizes := map[string]int{}
		for _, p := range projects {
			sizes[p.Repository.ID] = p.Sessions
		}
		return sizes
	}
	assert.Equal(t, map[string]int{root: 3, alone: 1}, sizes())
	require.NoError(t, db.AnswerSame(ctx, alone, root, true))
	assert.Equal(t, map[string]int{root: 4}, sizes(), "and it can come back to all of them")
}

// A copy that is not there any more, or is a temporary one, does not give the project its name.
func TestProjects_NameOfTheJoined(t *testing.T) {
	const address = "https://example.com/sample/shop.git"
	root, err := os.MkdirTemp(".", "folder-") // The folder of t.TempDir is a temporary one.
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, os.RemoveAll(root)) })
	root, err = filepath.Abs(root)
	require.NoError(t, err)
	there := writeRepository(t, filepath.Join(root, "shop"), address)
	for name, other := range map[string]string{"gone": "/home/dev/old/shop", "temporary": writeRepository(t, filepath.Join(realTempDir(t), "shop"), address)} {
		db := openTestDB(t)
		h := day(1, "go")
		h.Folder, h.Remote = other, address
		store(t, db, codexFile("a"), &h.Batch)
		h = day(9, "go")
		h.Folder, h.Remote = there, address
		store(t, db, codexFile("b"), &h.Batch)
		projects, err := db.Projects(context.Background())
		require.NoError(t, err)
		require.Len(t, projects, 1, name)
		assert.Equal(t, there, projects[0].Repository.Path, name)
		assert.False(t, projects[0].Repository.Temporary, name)
	}
}

// Two folders are two projects again when one is a copy of something else now, such as a fork.
func TestProjects_AnotherAddress(t *testing.T) {
	db, ctx, folder := openTestDB(t), context.Background(), realTempDir(t)
	const address = "https://example.com/sample/shop.git"
	inFolder(t, db, writeRepository(t, filepath.Join(folder, "a"), address), 9, "a")
	inFolder(t, db, writeRepository(t, filepath.Join(folder, "b"), address), 8, "b")
	count := func() int {
		projects, err := db.Projects(ctx)
		require.NoError(t, err)
		return len(projects)
	}
	assert.Equal(t, 1, count())
	require.NoError(t, db.setConsents(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{HideText: ptr(true)}, 1))
	require.NoError(t, db.FindProjects(ctx))
	assert.Equal(t, 1, count(), "also when the addresses are not stored any more")
	require.NoError(t, db.setConsents(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{HideText: ptr(false)}, 1))
	inFolder(t, db, filepath.Join(folder, "a"), 9, "a")
	inFolder(t, db, filepath.Join(folder, "b"), 8, "b")
	assert.Equal(t, 1, count())

	writeRepository(t, filepath.Join(folder, "b"), "https://example.com/other/shop.git")
	db.folders = &folders{}
	require.NoError(t, db.FindProjects(ctx))
	assert.Equal(t, 2, count())
}

func TestIsTemporary(t *testing.T) {
	for folder, want := range map[string]bool{
		"/private/tmp/run-1/work": true, "/var/folders/x1/T/work": true, "/home/dev/scratchpad/001": true, "/tmp/a": true,
		"/home/dev/tmp.Ab12/work": true, "/home/dev/.tmp/x": true, "/Users/dev/Temp": true, "/run/user/1000/x": true,
		"/opt/builds/TestShop_Open3417161437/001": true, "/opt/builds/TestShop3417161437/002/repository": true,
		"/opt/pytest-of-dev/pytest-4/test_a0": true,
		"/home/dev/work":                      false, "/home/dev/tests/001": false, "/home/dev/TestShop": false, "/home/dev/template": false,
		"/home/dev/attempt": false, "/home/dev/tmp-tools": false, "/srv/run/shop": false, "": false,
	} {
		assert.Equal(t, want, isTemporary(folder), folder)
	}
}

// Whether a folder is a temporary one stays known when its path is too old to be stored.
func TestProjects_Temporary(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	inFolder(t, db, "/opt/builds/TestShop341/001", 9, "a")
	inFolder(t, db, "/home/dev/shop", 8, "b")
	temporary := func() (is []bool) {
		projects, err := db.Projects(ctx)
		require.NoError(t, err)
		for _, p := range projects {
			is = append(is, p.Repository.Temporary)
		}
		return is
	}
	assert.Equal(t, []bool{false, true}, temporary())
	// A file from before has no answer yet.
	require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error {
		return q.SetTemporary(ctx, codingsqlite.SetTemporaryParams{ID: repositoryID("/opt/builds/TestShop341/001")})
	}))
	require.NoError(t, db.FindProjects(ctx))
	assert.Equal(t, []bool{false, true}, temporary())
	require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error {
		_, err := q.ExpireRepositories(ctx, time.Now().UnixMicro())
		return err
	}))
	assert.Equal(t, []bool{false, true}, temporary())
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
	projects, err := db.Projects(ctx)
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
	projects, err = db.Projects(ctx)
	require.NoError(t, err)
	oldest := projects[0].Joined[1]
	assert.Empty(t, oldest.Path)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, -9), oldest.LastUsed, 48*time.Hour)
	require.NoError(t, db.Separate(ctx, ids[1]))
	projects, err = db.Projects(ctx)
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
	projects, err := db.Projects(ctx)
	require.NoError(t, err)
	require.Len(t, projects, 2)
	assert.Equal(t, []string{"shop-2", "shop-1", "shop-0"}, []string{projects[0].Repository.Name, projects[1].Repository.Name, projects[1].Joined[0].Name})
}

// The other project can become a part of a repository, or have no session for a time.
func TestProjects_JoinOutlivesChanges(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	old, target, mono := repositoryID("/home/dev/old/shop"), repositoryID("/home/dev/mono/shop"), "/home/dev/mono"
	inFolder(t, db, "/home/dev/old/shop", 9, "a")
	inFolder(t, db, "/home/dev/mono/shop", 7, "b")
	require.NoError(t, db.AnswerSame(ctx, old, target, true))
	require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error { return linkProject(ctx, q, target, mono, all) }))
	projects, err := db.Projects(ctx)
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
	projects, err = db.Projects(ctx)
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

// A permission for one copy is none for the other: the two are one project only while it is the same.
func TestMayTell_OfTwoCopies(t *testing.T) {
	db, ctx, folder := openTestDB(t), context.Background(), realTempDir(t)
	folders := make([]string, 3)
	ids := make([]string, 3)
	for i, name := range []string{"a", "b", "c"} {
		folders[i] = writeRepository(t, filepath.Join(folder, name), "https://example.com/sample/shop.git")
		ids[i] = repositoryID(folders[i])
		inFolder(t, db, folders[i], 9-i, name)
	}
	claude := []agentlog.Agent{agentlog.ClaudeCode}
	require.NoError(t, db.forbidAll(ctx))
	require.NoError(t, db.allowProject(ctx, claude, folders[0], 1))
	mayTell := func() (may []bool) {
		for _, id := range ids {
			ok, err := db.MayTell(ctx, id)
			require.NoError(t, err)
			may = append(may, ok)
		}
		return may
	}
	assert.Equal(t, []bool{true, false, false}, mayTell())
	at, err := db.ProjectAt(ctx, folders[0])
	require.NoError(t, err)
	assert.Equal(t, 1, projectNamed(t, db, at.Path).Sessions, "nothing of the others is in it")

	require.NoError(t, db.allowProject(ctx, claude, folders[1], 2))
	assert.Equal(t, []bool{true, true, false}, mayTell())
	at, err = db.ProjectAt(ctx, folders[0])
	require.NoError(t, err)
	assert.Equal(t, 2, projectNamed(t, db, at.Path).Sessions)

	require.NoError(t, db.forbidProject(ctx, at.ID))
	assert.Equal(t, []bool{false, false, false}, mayTell())
	projects, err := db.Projects(ctx)
	require.NoError(t, err)
	assert.Len(t, projects, 1)
}
