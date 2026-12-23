package coding

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
)

// writeTree makes files with their folders. A name that ends in a slash is an empty folder.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		full := filepath.Join(root, name)
		if name[len(name)-1] == '/' {
			require.NoError(t, os.MkdirAll(full, 0o700))
			continue
		}
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o700))
		require.NoError(t, os.WriteFile(full, []byte(text), 0o600))
	}
}

// realTempDir has no link in its path, as on a Mac.
func realTempDir(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return root
}

func TestProjectFolder(t *testing.T) {
	home := filepath.Join(realTempDir(t), "home")
	t.Setenv("HOME", home)
	writeTree(t, home, map[string]string{
		".git/":         "", // The settings of the user are in a repository.
		"notes/list.md": "",

		"shop/.git/worktrees/fix/commondir": "../..\n",
		"shop/.git/worktrees/fix/gitdir":    home + "/shop-fix/.git\n",
		"shop/web/src/":                     "",
		"shop-fix/.git":                     "gitdir: " + home + "/shop/.git/worktrees/fix\n",
		"shop-fix/web/":                     "",

		"shop/lib/.git":                         "gitdir: ../.git/modules/lib\n",
		"shop/lib/src/":                         "",
		"shop/.git/modules/lib/":                "",
		"bare.git/worktrees/main/commondir":     "../..",
		"bare.git/worktrees/main/gitdir":        "../../../bare-main/.git",
		"bare-main/.git":                        "gitdir: ../bare.git/worktrees/main",
		"hidden/.bare/worktrees/main/commondir": "../..",
		"hidden/.bare/worktrees/main/gitdir":    home + "/hidden/main/.git",
		"hidden/main/.git":                      "gitdir: ../.bare/worktrees/main",

		"moved/.git":  "gitdir: /gone/.git/worktrees/moved",
		"broken/.git": "what is this",
	})
	for folder, want := range map[string]string{
		"shop":         "shop",
		"shop/web/src": "shop",
		"shop-fix":     "shop",
		"shop-fix/web": "shop",
		"shop/lib":     "shop/lib",
		"shop/lib/src": "shop/lib",
		"bare-main":    "bare.git",
		"hidden/main":  "hidden",
		"broken":       "broken",
		"notes":        "notes",
	} {
		project, there := projectFolder(filepath.Join(home, folder))
		assert.Equal(t, filepath.Join(home, want), project, folder)
		assert.True(t, there, folder)
	}
	for _, folder := range []string{home, home + "/", "/", "/root", "/Users/dev"} {
		project, there := projectFolder(folder)
		assert.Empty(t, project, folder)
		assert.True(t, there, folder)
	}
	require.NoError(t, os.Symlink(filepath.Join(home, "shop"), filepath.Join(home, "link")))
	require.NoError(t, os.Symlink(home, filepath.Join(home, "..", "other-home")))
	t.Setenv("HOME", filepath.Join(home, "..", "other-home"))
	for folder, want := range map[string]string{
		home + "/link/web": home + "/shop", home + "/shop/": home + "/shop", home + "/notes": home + "/notes", home: "",
	} {
		project, there := projectFolder(folder)
		assert.Equal(t, want, project, folder)
		assert.True(t, there, folder)
	}
	// The files do not say it: the folder is gone, or the repository of the worktree is.
	for _, folder := range []string{home + "/shop/old/part", home + "/moved", home + "/shop/web/src/a-file", "shop"} {
		project, there := projectFolder(folder)
		assert.Equal(t, folder, project)
		assert.False(t, there, folder)
	}
}

func TestFolders_DoNotWaitForASlowDisk(t *testing.T) {
	var f folders
	slow := &look{at: time.Now(), done: make(chan struct{})}
	f.looks = map[string]*look{"/slow": slow}
	started := time.Now()
	project, there := f.projectOf("/slow")
	assert.Equal(t, "/slow", project)
	assert.False(t, there)
	assert.GreaterOrEqual(t, time.Since(started), lookFor-10*time.Millisecond)

	// It does not wait again, and takes the answer when it comes.
	started = time.Now()
	_, there = f.projectOf("/slow")
	assert.False(t, there)
	assert.Less(t, time.Since(started), lookFor/2)
	slow.project, slow.there = "/project", true
	close(slow.done)
	project, there = f.projectOf("/slow")
	assert.Equal(t, "/project", project)
	assert.True(t, there)
}

func storeIn(t *testing.T, db *DB, id, folder string, at time.Time) {
	t.Helper()
	store(t, db, mainFile(id), &newHistory(folder, at).prompt("Work on "+id).answer(1).Batch)
}

func projectsOf(t *testing.T, db *DB) map[string]string {
	t.Helper()
	page, err := db.Sessions(context.Background(), &SessionQuery{Limit: 100})
	require.NoError(t, err)
	projects := map[string]string{}
	for i := range page.Sessions {
		projects[page.Sessions[i].ID] = page.Sessions[i].Repository.Path
	}
	return projects
}

func TestSessions_OfAProject(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	t.Setenv("HOME", filepath.Join(root, "home"))
	writeTree(t, root, map[string]string{
		"home/": "", "shop/.git/worktrees/fix/commondir": "../..", "shop/.git/worktrees/fix/gitdir": "../../../../shop-fix/.git", "shop/web/": "", "shop-fix/.git": "gitdir: ../shop/.git/worktrees/fix",
		"notes/": "",
	})
	shop := filepath.Join(root, "shop")
	storeIn(t, db, "web", shop+"/web", start)
	storeIn(t, db, "fix", shop+"-fix", start.Add(time.Minute))
	storeIn(t, db, "main", shop, start.Add(2*time.Minute))
	storeIn(t, db, "notes", root+"/notes", start.Add(3*time.Minute))
	storeIn(t, db, "home", root+"/home", start.Add(4*time.Minute))
	require.Equal(t, map[string]string{"web": shop, "fix": shop, "main": shop, "notes": root + "/notes", "home": ""}, projectsOf(t, db))

	page, err := db.Sessions(ctx, &SessionQuery{})
	require.NoError(t, err)
	require.Len(t, page.Repositories, 3)
	assert.Equal(t, FacetValue{Value: repositoryID(shop), Label: "shop", Count: 3}, page.Repositories[0])
	for _, tt := range []struct {
		projects, want []string
	}{
		{[]string{repositoryID(shop)}, []string{"main", "fix", "web"}},
		{[]string{NoProject}, []string{"home"}},
		{[]string{NoProject, repositoryID(root + "/notes")}, []string{"home", "notes"}},
		{[]string{repositoryID(shop + "/web")}, nil},
	} {
		page, err := db.Sessions(ctx, &SessionQuery{Filter: Filter{Projects: tt.projects}, Limit: 10})
		require.NoError(t, err)
		assert.Equal(t, tt.want, idsOf(page.Sessions))
	}

	// A folder that is gone stays in the project that it had, and one that was never seen is
	// its own.
	require.NoError(t, os.RemoveAll(shop+"-fix"))
	db.folders = &folders{}
	storeIn(t, db, "later", shop+"-fix", start.Add(5*time.Minute))
	storeIn(t, db, "never", shop+"-other", start.Add(6*time.Minute))
	projects := projectsOf(t, db)
	assert.Equal(t, shop, projects["later"])
	assert.Equal(t, shop+"-other", projects["never"])

	// Text that was hidden comes back from the histories, also without the folders.
	require.NoError(t, os.RemoveAll(shop))
	db.folders = &folders{}
	require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error { return q.HideRepositories(ctx) }))
	storeIn(t, db, "later", shop+"-fix", start.Add(5*time.Minute))
	assert.Equal(t, shop+"-fix", projectsOf(t, db)["later"])
	storeIn(t, db, "web", shop+"/web", start)
	projects = projectsOf(t, db)
	assert.Equal(t, shop, projects["later"])
	assert.Equal(t, shop, projects["web"])

	// The name of the project goes with the last session of any of its folders.
	for _, id := range []string{"main", "fix", "later"} {
		require.NoError(t, db.DeleteSession(ctx, id))
	}
	assert.Equal(t, shop, projectsOf(t, db)["web"])
	require.NoError(t, db.DeleteSession(ctx, "web"))
	for _, folder := range []string{shop, shop + "/web", shop + "-fix"} {
		_, err := db.q.ProjectOf(ctx, repositoryID(folder))
		require.ErrorIs(t, err, sql.ErrNoRows, folder)
	}
}

// A repository can become a part of another one, and its folders go with it.
func TestSessions_AProjectThatMoves(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	writeTree(t, root, map[string]string{"mono/shop/web/": ""})
	mono := filepath.Join(root, "mono")
	storeIn(t, db, "web", mono+"/shop/web", start)
	assert.Equal(t, map[string]string{"web": mono + "/shop/web"}, projectsOf(t, db))

	writeTree(t, root, map[string]string{"mono/shop/.git/": ""})
	db.folders = &folders{}
	require.NoError(t, db.FindProjects(ctx, nil))
	assert.Equal(t, map[string]string{"web": mono + "/shop"}, projectsOf(t, db))

	require.NoError(t, os.Rename(mono+"/shop/.git", mono+"/.git"))
	db.folders = &folders{}
	storeIn(t, db, "shop", mono+"/shop", start.Add(time.Minute))
	assert.Equal(t, map[string]string{"web": mono, "shop": mono}, projectsOf(t, db))
	require.NoError(t, db.DeleteSession(ctx, "shop"))
	assert.Equal(t, map[string]string{"web": mono}, projectsOf(t, db))

	t.Setenv("HOME", mono)
	db.folders = &folders{}
	require.NoError(t, db.FindProjects(ctx, nil))
	assert.Equal(t, map[string]string{"web": mono + "/shop/web"}, projectsOf(t, db), "what is in the home folder is no part of it")
}

// A worktree that was deleted can come back as one of another repository.
func TestSessions_AFolderThatIsSomethingElseNow(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	writeTree(t, root, map[string]string{
		"shop/.git/worktrees/fix/commondir": "../..", "blog/.git/worktrees/fix/commondir": "../..",
		"shop/.git/worktrees/fix/gitdir": "../../../../fix/.git", "blog/.git/worktrees/fix/gitdir": "../../../../fix/.git",
		"fix/.git": "gitdir: ../shop/.git/worktrees/fix", "shop/docs/": "",
	})
	storeIn(t, db, "fix", root+"/fix", start)
	storeIn(t, db, "docs", root+"/shop/docs", start.Add(time.Minute))
	want := map[string]string{"fix": root + "/shop", "docs": root + "/shop"}
	require.Equal(t, want, projectsOf(t, db))

	writeTree(t, root, map[string]string{"fix/.git": "gitdir: ../blog/.git/worktrees/fix", "shop/docs/.git/": ""})
	db.folders = &folders{}
	require.NoError(t, db.FindProjects(ctx, nil))
	assert.Equal(t, want, projectsOf(t, db))

	// A repository that was made by mistake holds nothing back.
	require.NoError(t, os.RemoveAll(root+"/shop/.git"))
	db.folders = &folders{}
	require.NoError(t, db.FindProjects(ctx, nil))
	assert.Equal(t, map[string]string{"fix": root + "/shop", "docs": root + "/shop/docs"}, projectsOf(t, db))
}

func TestFindProjects_BringsNoOldPathBack(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	writeTree(t, root, map[string]string{"shop/web/": ""})
	storeIn(t, db, "web", root+"/shop/web", time.Now())
	writeTree(t, root, map[string]string{"shop/.git/": ""})
	db.folders = &folders{}
	// The look at the folder ends only after the path is gone.
	slow := &look{at: time.Now(), done: make(chan struct{}), project: root + "/shop", there: true}
	db.folders.looks = map[string]*look{root + "/shop/web": slow}
	go func() {
		defer close(slow.done)
		assert.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error {
			_, err := q.ExpireRepositories(ctx, time.Now().Add(time.Hour).UnixMicro())
			return err
		}))
	}()
	require.NoError(t, db.FindProjects(ctx, nil))
	assert.Equal(t, map[string]string{"web": ""}, projectsOf(t, db))
}

// A Mac finds "Shop" also as "shop".
func TestFolders_TwoNames(t *testing.T) {
	root := realTempDir(t)
	writeTree(t, root, map[string]string{"Shop/web/": "", "shop/web/": "", "notes/": ""})
	var f folders
	f.learnNames([]string{root + "/shop", root + "/Shop", root + "/notes", root + "/shop"}, strings.EqualFold)
	for folder, want := range map[string]string{"shop": "Shop", "Shop": "Shop", "notes": "notes"} {
		project, there := f.projectOf(filepath.Join(root, folder))
		assert.True(t, there)
		assert.Equal(t, filepath.Join(root, want), project)
	}
	assert.True(t, f.left(root+"/shop", repositoryID(root+"/shop")))
	assert.True(t, sameFolder(root+"/shop", root+"/notes/../shop"))
	assert.False(t, sameFolder(root+"/shop", root+"/notes"))
	assert.False(t, sameFolder(root+"/gone", root+"/gone"))
}

// What the user said about a finding stays when its folder becomes a part of a project.
func TestFindings_OfAFolderThatGetsAProject(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	writeTree(t, root, map[string]string{"shop/web/": ""})
	for i := range 3 {
		h := doing(9-i, "a", "make migrate", "make seed", "make serve")
		h.Folder = filepath.Join(root, "shop/web")
		store(t, db, mainFile(fmt.Sprintf("s%d", i)), &h.Batch)
	}
	before := theFinding(t, db, FindingRepeated)
	require.NoError(t, db.Decide(ctx, []string{before.ID}, &Decision{State: DecisionRejected, Reason: "I like to type"}))

	writeTree(t, root, map[string]string{"shop/.git/": ""})
	db.folders = &folders{}
	require.NoError(t, db.FindProjects(ctx, nil))
	after := theFinding(t, db, FindingRepeated)
	assert.NotEqual(t, before.ID, after.ID)
	assert.Equal(t, DecisionRejected, after.Decision.State)
	assert.Equal(t, "I like to type", after.Decision.Reason)
	reviewed, err := db.Review(ctx, after.ID, Review{Verdict: "right"})
	require.NoError(t, err)
	assert.Equal(t, DecisionRejected, reviewed.Decision.State)
	answers, err := db.q.ListAnswers(ctx)
	require.NoError(t, err)
	assert.Len(t, answers, 1, "it moved to the new id")
}

// An answer from a folder still counts when only the other folders of its project have sessions.
func TestFindings_OfAFolderThatIsEmptyNow(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	writeTree(t, root, map[string]string{"shop/a/": "", "shop/b/": ""})
	for i, folder := range []string{"a", "a", "a", "b", "b", "b"} {
		h := doing(9-i, "a", "make migrate", "make seed", "make serve")
		h.Folder = filepath.Join(root, "shop", folder)
		store(t, db, mainFile(fmt.Sprintf("s%d", i)), &h.Batch)
	}
	findings, err := db.Findings(ctx)
	require.NoError(t, err)
	for i := range findings {
		if f := &findings[i]; f.Kind == FindingRepeated && f.Repository.Name == "a" {
			require.NoError(t, db.Decide(ctx, []string{f.ID}, &Decision{State: DecisionRejected, Reason: "no"}))
		}
	}
	writeTree(t, root, map[string]string{"shop/.git/": ""})
	db.folders = &folders{}
	require.NoError(t, db.FindProjects(ctx, nil))
	for _, id := range []string{"s0", "s1", "s2"} {
		require.NoError(t, db.DeleteSession(ctx, id))
	}
	assert.Equal(t, DecisionRejected, theFinding(t, db, FindingRepeated).Decision.State)
	folders, err := db.q.ListFolders(ctx)
	require.NoError(t, err)
	for _, folder := range folders {
		assert.NotEqual(t, "a", *folder.Name, "the name goes with the last session")
	}
}

func TestSessions_OfAPeriod(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	day := func(n int) time.Time { return start.AddDate(0, 0, n) }
	before := newHistory("/home/dev/shop", day(-3)).prompt("a").answer(1)
	around := newHistory("/home/dev/shop", day(-3).Add(time.Hour)).prompt("b").answer(1)
	around.at = day(3)
	around.prompt("c").answer(1)
	ends := newHistory("/home/dev/shop", day(-3).Add(2*time.Hour)).prompt("d")
	ends.at = day(1)
	ends.step(agentlog.Tool, "mcp__tracker__get_issue", time.Second, func(step *agentlog.Step) { step.Mark = agentlog.Failed })
	inside := newHistory("/home/dev/shop", day(0)).prompt("e").answer(1).
		step(agentlog.Tool, "mcp__tracker__get_issue", time.Second, nil)
	after := newHistory("/home/dev/shop", day(4)).prompt("f").answer(1)
	for id, h := range map[string]*history{"before": before, "around": around, "ends": ends, "inside": inside, "after": after} {
		store(t, db, mainFile(id), &h.Batch)
	}
	for _, tt := range []struct {
		name     string
		from, to time.Time
		want     []string
	}{
		{"all", time.Time{}, time.Time{}, []string{"after", "around", "ends", "inside", "before"}},
		{"both ends", day(-1), day(2), []string{"ends", "inside"}},
		{"the end is not in it", day(-1), day(1), []string{"inside"}},
		{"from", day(3), time.Time{}, []string{"after", "around"}},
		{"to", time.Time{}, day(-2), []string{"around", "ends", "before"}},
	} {
		page, err := db.Sessions(ctx, &SessionQuery{Filter: Filter{From: tt.from, To: tt.to}, Limit: 10})
		require.NoError(t, err)
		assert.Equal(t, tt.want, idsOf(page.Sessions), tt.name)
	}

	extensions, sessions, err := db.Extensions(ctx, &Filter{From: day(1), To: day(2)})
	require.NoError(t, err)
	assert.Equal(t, 1, sessions)
	require.Len(t, extensions, 1)
	assert.Equal(t, []int64{1, 1}, []int64{extensions[0].Uses, extensions[0].Failed})
}

func TestSessions_OfAMachine(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	storeIn(t, db, "here", "/home/dev/shop", start)
	storeIn(t, db, "there", "/home/dev/shop", start.Add(time.Minute))
	require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO machines (id, name, here) VALUES ('other', 'attic', 0);
			UPDATE sessions SET machine = 'other' WHERE public_id = 'there'`)
		return err
	}))

	page, err := db.Sessions(ctx, &SessionQuery{Limit: 10})
	require.NoError(t, err)
	require.Len(t, page.Machines, 2)
	here := page.Sessions[1].Machine
	assert.NotEmpty(t, here.ID)
	assert.NotEmpty(t, here.Name)
	assert.Equal(t, Machine{ID: "other", Name: "attic"}, page.Sessions[0].Machine)
	page, err = db.Sessions(ctx, &SessionQuery{Filter: Filter{Machines: []string{here.ID}}, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, []string{"here"}, idsOf(page.Sessions))
	assert.Len(t, page.Machines, 2, "the values of a filter are counted without it")
}
