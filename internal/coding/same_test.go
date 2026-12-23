package coding

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	codingschema "github.com/continua-ai/continua/db/schema/coding"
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
	assert.Nil(t, sessions[0].Copy, "the fork has only one folder")
	assert.Equal(t, []string{"second", "second", "first"}, []string{sessions[1].Copy.Parent, sessions[2].Copy.Parent, sessions[3].Copy.Parent})
	require.ErrorIs(t, db.AnswerSame(ctx, shop.Repository.ID, shop.Repository.ID, true), ErrSameProject)
	require.ErrorIs(t, db.AnswerSame(ctx, "gone", shop.Repository.ID, true), ErrNotFound)

	alone := shop.Joined[0].ID
	require.NoError(t, db.Separate(ctx, alone))
	require.ErrorIs(t, db.Separate(ctx, alone), ErrNotFound)
	inFolder(t, db, first, 1, "e")
	require.NoError(t, db.FindProjects(ctx, nil))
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
	const there = "/home/dev/shop"
	for name, other := range map[string]string{"gone": "/home/dev/old/shop", "temporary": writeRepository(t, filepath.Join(realTempDir(t), "shop"), address)} {
		db := openTestDB(t)
		looked := &look{at: time.Now().Add(time.Hour), done: make(chan struct{}), project: there, git: there + "/.git", remote: remoteID(address), there: true}
		close(looked.done)
		db.folders.looks = map[string]*look{there: looked} // The folder of t.TempDir is a temporary one.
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

// copyIn stores a session of these days ago in a copy of one repository.
func copyIn(t *testing.T, db *DB, folder string, daysAgo int, name string) {
	t.Helper()
	h := day(daysAgo, name).sh("go test ./... | tail", failOutput, agentlog.OK)
	h.Folder, h.Remote = folder, "https://example.com/sample/shop.git"
	store(t, db, codexFile(name), &h.Batch)
}

// groupsOf returns the names of the folders of each project. A second look for copies changes nothing.
func groupsOf(t *testing.T, db *DB) (groups []string) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, db.FindProjects(ctx, nil))
	said, err := db.q.ListSame(ctx)
	require.NoError(t, err)
	settings, err := db.q.GetSettings(ctx)
	require.NoError(t, err)
	require.NoError(t, db.FindProjects(ctx, nil))
	again, err := db.q.ListSame(ctx)
	require.NoError(t, err)
	assert.Equal(t, said, again)
	settingsAgain, err := db.q.GetSettings(ctx)
	require.NoError(t, err)
	assert.Equal(t, settings, settingsAgain)
	projects, err := db.Projects(ctx)
	require.NoError(t, err)
	for _, p := range projects {
		group := []string{p.Repository.Name}
		for _, folder := range p.Joined {
			group = append(group, folder.Name)
		}
		slices.Sort(group)
		groups = append(groups, strings.Join(group, "+"))
	}
	slices.Sort(groups)
	return groups
}

// A copy that is separated stays alone when the others are used again, or when a new one comes.
func TestProjects_SeparatedStaysAlone(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	copyIn(t, db, "/home/dev/a", 9, "a")
	copyIn(t, db, "/home/dev/b", 8, "b")
	require.Equal(t, []string{"a+b"}, groupsOf(t, db))
	require.NoError(t, db.Separate(ctx, repositoryID("/home/dev/a")))
	copyIn(t, db, "/home/dev/a", 3, "a2")
	copyIn(t, db, "/home/dev/c", 2, "c")
	assert.Equal(t, []string{"a", "b+c"}, groupsOf(t, db))

	// Joined with a folder that is no copy it stays apart from the copies, and with one of them it is
	// one of all.
	inFolder(t, db, "/home/dev/x", 1, "x")
	require.NoError(t, db.AnswerSame(ctx, repositoryID("/home/dev/x"), repositoryID("/home/dev/a"), true))
	assert.Equal(t, []string{"a+x", "b+c"}, groupsOf(t, db))
	require.NoError(t, db.AnswerSame(ctx, repositoryID("/home/dev/a"), repositoryID("/home/dev/c"), true))
	assert.Equal(t, []string{"a+b+c+x"}, groupsOf(t, db))
}

// A project that others were joined with can be deleted, or become a part of another repository.
func TestProjects_JoinedWithOneThatIsGone(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	copyIn(t, db, "/home/dev/a", 9, "a")
	copyIn(t, db, "/home/dev/b", 8, "b")
	copyIn(t, db, "/home/dev/c", 7, "c")
	inFolder(t, db, "/home/dev/x", 6, "x")
	require.Equal(t, []string{"a+b+c", "x"}, groupsOf(t, db))
	projects, err := db.Projects(ctx)
	require.NoError(t, err)
	root := projects[1].Repository
	require.NoError(t, db.AnswerSame(ctx, repositoryID("/home/dev/x"), root.ID, true))
	require.Equal(t, []string{"a+b+c+x"}, groupsOf(t, db))
	sessions, err := db.allSessions(ctx)
	require.NoError(t, err)
	for i := range sessions {
		if sessions[i].own.ID == root.ID {
			require.NoError(t, db.DeleteSession(ctx, sessions[i].ID))
		}
	}
	projects, err = db.Projects(ctx)
	require.NoError(t, err)
	assert.Len(t, projects, 2, "x has no address, and the other two are one")
	copyIn(t, db, root.Path, 1, "again")
	assert.Equal(t, []string{"a+b+c+x"}, groupsOf(t, db))

	db = openTestDB(t)
	inFolder(t, db, "/home/dev/mono", 9, "m")
	inFolder(t, db, "/home/dev/mono/shop", 8, "s")
	mono, shop := repositoryID("/home/dev/mono"), repositoryID("/home/dev/mono/shop")
	require.NoError(t, db.AnswerSame(ctx, mono, shop, true))
	require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error { return linkProject(ctx, q, shop, "/home/dev/mono", all) }))
	copyIn(t, db, "/home/dev/mono", 7, "m2")
	copyIn(t, db, "/home/dev/z", 6, "z")
	copyIn(t, db, "/home/dev/mono", 1, "m3")
	assert.Equal(t, []string{"mono+z"}, groupsOf(t, db))
}

// What the user joined brings the copies of both, and gives the name.
func TestProjects_JoinTwoGroups(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	copyIn(t, db, "/home/dev/a", 1, "a")
	copyIn(t, db, "/home/dev/b", 2, "b")
	inFolder(t, db, "/home/dev/d", 5, "d")
	root := projectNamed(t, db, "/home/dev/a").Repository.ID
	require.NoError(t, db.AnswerSame(ctx, root, repositoryID("/home/dev/d"), true))
	assert.Equal(t, []string{"a+b+d"}, groupsOf(t, db))
	assert.Equal(t, repositoryID("/home/dev/d"), projectNamed(t, db, "/home/dev/d").Repository.ID)
}

// What the user joined with a folder goes with it when it is separated, and does not bring it back.
func TestSeparate_WithItsOwn(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	inFolder(t, db, "/home/dev/a", 9, "a")
	inFolder(t, db, "/home/dev/b", 8, "b")
	a, b := repositoryID("/home/dev/a"), repositoryID("/home/dev/b")
	require.NoError(t, db.AnswerSame(ctx, b, a, true))
	copyIn(t, db, "/home/dev/r", 1, "r")
	copyIn(t, db, "/home/dev/a", 6, "a2")
	copyIn(t, db, "/home/dev/b", 5, "b2")
	require.Equal(t, []string{"a+b+r"}, groupsOf(t, db))
	require.NoError(t, db.Separate(ctx, a))
	assert.Equal(t, []string{"a+b", "r"}, groupsOf(t, db))
	copyIn(t, db, "/home/dev/c", 4, "c")
	assert.Equal(t, []string{"a+b", "c+r"}, groupsOf(t, db))
}

// The answers from the time when Continua still asked: a no for a copy stays.
func TestOpen_AnswersFromBefore(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	schema, err := codingschema.Migrations.ReadFile("0016_joined_copies.sql")
	require.NoError(t, err)
	_, change, ok := strings.Cut(string(schema), "\nINSERT OR IGNORE")
	require.True(t, ok)
	for i, name := range []string{"a", "b", "c", "other"} {
		inFolder(t, db, "/home/dev/"+name, 9-i, name)
	}
	require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
		for _, answer := range [][2]string{{"a", "b"}, {"c", "other"}} {
			_, err := tx.ExecContext(ctx, "INSERT INTO same_projects (project, other, same, answered_at) VALUES (?, ?, 0, 1)",
				repositoryID("/home/dev/"+answer[0]), repositoryID("/home/dev/"+answer[1]))
			if err != nil {
				return err
			}
		}
		for _, name := range []string{"a", "b", "c"} {
			if _, err := tx.ExecContext(ctx, "UPDATE repositories SET remote = 'x' WHERE id = ?", repositoryID("/home/dev/"+name)); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, "INSERT OR IGNORE"+change)
		return err
	}))
	assert.Equal(t, []string{"a", "b+c", "other"}, groupsOf(t, db))
}

// A join that failed comes with the next import.
func TestJoinCopies_Again(t *testing.T) {
	db := openTestDB(t)
	copyIn(t, db, "/home/dev/a", 9, "a")
	copyIn(t, db, "/home/dev/b", 8, "b")
	require.NoError(t, db.write(context.Background(), func(q *codingsqlite.Queries) error {
		_, err := q.Separate(context.Background(), projectNamed(t, db, "/home/dev/b").Joined[0].ID)
		return err
	}))
	db.toJoin.Store(true)
	inFolder(t, db, "/home/dev/x", 7, "x")
	projects, err := db.Projects(context.Background())
	require.NoError(t, err)
	assert.Len(t, projects, 2)
	assert.False(t, db.toJoin.Load())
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
	require.NoError(t, db.FindProjects(ctx, nil))
	assert.Equal(t, 1, count(), "also when the addresses are not stored any more")
	require.NoError(t, db.setConsents(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{HideText: ptr(false)}, 1))
	inFolder(t, db, filepath.Join(folder, "a"), 9, "a")
	inFolder(t, db, filepath.Join(folder, "b"), 8, "b")
	assert.Equal(t, 1, count())

	writeRepository(t, filepath.Join(folder, "b"), "https://example.com/other/shop.git")
	db.folders = &folders{}
	require.NoError(t, db.FindProjects(ctx, nil))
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
	require.NoError(t, db.FindProjects(ctx, nil))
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

// A yes counts for the folders that the user joined, and not through one that is deleted.
func TestAllowProject_ThroughADeletedOne(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	for i, name := range []string{"a", "b", "g"} {
		inFolder(t, db, "/home/dev/"+name, 9-i, name)
	}
	a, b, g := repositoryID("/home/dev/a"), repositoryID("/home/dev/b"), repositoryID("/home/dev/g")
	require.NoError(t, db.AnswerSame(ctx, a, g, true))
	require.NoError(t, db.AnswerSame(ctx, b, g, true))
	sessions, err := db.allSessions(ctx)
	require.NoError(t, err)
	require.NoError(t, db.DeleteSession(ctx, sessions[0].ID))
	require.NoError(t, db.forbidAll(ctx))
	require.NoError(t, db.allowProject(ctx, []agentlog.Agent{agentlog.ClaudeCode}, "/home/dev/a", 1))
	may, err := db.MayTell(ctx, a)
	require.NoError(t, err)
	assert.True(t, may)
	may, err = db.MayTell(ctx, b)
	require.NoError(t, err)
	assert.False(t, may)
}

// The chats of an app that makes a folder for each of them are one project, and no temporary folders.
func TestProjects_ChatsWithoutAProject(t *testing.T) {
	ctx := context.Background()
	db, root := openTestDB(t), realTempDir(t)
	one, gone := filepath.Join(root, ".t3/scratch/one"), filepath.Join(root, ".t3/scratch/gone")
	writeTree(t, one, map[string]string{".git/": ""})
	inFolder(t, db, one, 1, "a")
	inFolder(t, db, gone, 2, "b")
	inFolder(t, db, "/home/dev/scratch/try", 3, "c")
	// So did an older version store them.
	require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE repositories SET project = id, temporary = 1 WHERE path LIKE '%/.t3/scratch/%'")
		return err
	}))
	require.NoError(t, db.FindProjects(ctx, nil))

	projects, err := db.Projects(ctx)
	require.NoError(t, err)
	require.Len(t, projects, 2)
	assert.Equal(t, "Chats without a project", projects[0].Repository.Name)
	assert.Equal(t, filepath.Join(root, ".t3/scratch"), projects[0].Repository.Path)
	assert.False(t, projects[0].Repository.Temporary)
	assert.Equal(t, 2, projects[0].Sessions)
	assert.True(t, projects[1].Repository.Temporary)
}

// The address in a history can come from files that only look like a repository, so it counts for no folder
// that is there.
func TestProjects_AddressThatTheFolderDoesNotHave(t *testing.T) {
	const address = "https://example.com/sample/private.git"
	for name, tt := range map[string]struct {
		files map[string]string
		// in is where the agent ran.
		in string
		// away is a folder that is not there while the history is read.
		away string
	}{
		"in a repository without an address":   {files: map[string]string{"work/.git/HEAD": "", "work/vendor/part/config": ""}, in: "work/vendor/part"},
		"in a folder whose repository is gone": {files: map[string]string{"work/.git": "gitdir: ../gone", "work/part/config": ""}, in: "work/part"},
		"in a folder that comes back":          {files: map[string]string{"work/config": ""}, in: "work", away: "work"},
		"in a deleted part of a folder":        {files: map[string]string{"work/.git": "junk", "work/part/config": ""}, in: "work/part", away: "work/part"},
	} {
		t.Run(name, func(t *testing.T) {
			db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
			private := writeRepository(t, filepath.Join(root, "private"), address)
			inFolder(t, db, private, 9, "private")
			writeTree(t, root, tt.files)
			inFolder(t, db, filepath.Join(root, tt.in), 3, "before")
			if tt.away != "" {
				require.NoError(t, os.RemoveAll(filepath.Join(root, tt.away)))
			}
			db.folders = &folders{}
			h := day(2, "go")
			h.Folder, h.Remote = filepath.Join(root, tt.in), address
			store(t, db, codexFile("here"), &h.Batch)
			if tt.away != "work" {
				row, err := db.q.GetFolder(ctx, repositoryID(filepath.Join(root, "work")))
				if !errors.Is(err, sql.ErrNoRows) {
					require.NoError(t, err)
				}
				assert.Nil(t, row.Remote, "also before the next look at all folders")
			}
			writeTree(t, root, tt.files)
			db.folders = &folders{}
			require.NoError(t, db.FindProjects(ctx, nil))
			assert.Equal(t, 1, projectNamed(t, db, private).Sessions)
		})
	}
}

// A folder that takes the place of a deleted copy is no copy, also when the copy had sessions in its
// subfolders.
func TestFindProjects_AFolderInPlaceOfACopy(t *testing.T) {
	const address = "https://example.com/sample/shop.git"
	for _, hidden := range []bool{false, true} {
		db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
		first := writeRepository(t, filepath.Join(root, "first"), address)
		second := writeRepository(t, filepath.Join(root, "second"), address)
		writeTree(t, root, map[string]string{"second/web/": ""})
		look := func() {
			inFolder(t, db, first, 9, "a")
			inFolder(t, db, second, 8, "b")
			inFolder(t, db, second+"/web", 7, "c")
		}
		look()
		if hidden {
			for _, hide := range []bool{true, false} {
				require.NoError(t, db.setConsents(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{HideText: ptr(hide)}, 1))
			}
		}
		require.NoError(t, os.RemoveAll(second))
		writeTree(t, root, map[string]string{"second/config/": "", "second/web/": ""})
		db.folders = &folders{}
		if hidden {
			look()
		}
		require.NoError(t, db.FindProjects(ctx, nil))
		assert.Equal(t, 1, projectNamed(t, db, first).Sessions, hidden)
	}
}

// Copies stay together while the config of one can't be read.
func TestFindProjects_UnreadConfig(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	const address = "https://example.com/sample/shop.git"
	inFolder(t, db, writeRepository(t, filepath.Join(root, "a"), address), 9, "a")
	inFolder(t, db, writeRepository(t, filepath.Join(root, "b"), address), 8, "b")
	looked := &look{at: time.Now().Add(time.Hour), done: make(chan struct{}), project: root + "/a", git: root + "/a/.git", there: true, unread: true}
	close(looked.done)
	db.folders = &folders{looks: map[string]*look{root + "/a": looked}}
	require.NoError(t, db.FindProjects(ctx, nil))
	projects, err := db.Projects(ctx)
	require.NoError(t, err)
	assert.Len(t, projects, 1)
}

// An address that was stored for a folder goes when the folder does not have it. A bare repository keeps it
// when its worktrees are gone.
func TestFindProjects_TakesAWrongAddressAway(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	const address = "https://example.com/sample/private.git"
	writeTree(t, root, map[string]string{
		"download/config": "", "work/.git/HEAD": "", "bare.git/config": "[remote \"origin\"]\n\turl = " + address + "\n",
		"bare.git/worktrees/fix/commondir": "../..", "bare.git/worktrees/fix/gitdir": root + "/fix/.git", "fix/.git": "gitdir: ../bare.git/worktrees/fix",
	})
	for i, folder := range []string{"download", "work", "fix"} {
		inFolder(t, db, filepath.Join(root, folder), 9-i, folder)
	}
	remote := remoteID(address)
	require.NoError(t, db.add(ctx, func(q *codingsqlite.Queries) error {
		for _, folder := range []string{"download", "work"} {
			if err := q.SetRemote(ctx, codingsqlite.SetRemoteParams{Remote: &remote, ID: repositoryID(filepath.Join(root, folder))}); err != nil {
				return err
			}
		}
		return nil
	}))
	require.NoError(t, os.RemoveAll(filepath.Join(root, "fix")))
	db.folders = &folders{}
	require.NoError(t, db.FindProjects(ctx, nil))
	addresses := map[string]string{}
	for _, folder := range []string{"download", "work", "bare.git"} {
		row, err := db.q.GetFolder(ctx, repositoryID(filepath.Join(root, folder)))
		require.NoError(t, err)
		addresses[folder] = deref(row.Remote)
	}
	assert.Equal(t, map[string]string{"download": "", "work": "", "bare.git": remote}, addresses)
	projects, err := db.Projects(ctx)
	require.NoError(t, err)
	assert.Len(t, projects, 3)
}
