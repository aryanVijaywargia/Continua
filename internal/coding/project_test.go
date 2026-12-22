package coding

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func TestProjectFolder(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	writeTree(t, home, map[string]string{
		".git/":         "", // The settings of the user are in a repository.
		"notes/list.md": "",

		"shop/.git/worktrees/fix/commondir": "../..\n",
		"shop/web/src/":                     "",
		"shop-fix/.git":                     "gitdir: " + home + "/shop/.git/worktrees/fix\n",
		"shop-fix/web/":                     "",

		"shop/lib/.git":                         "gitdir: ../.git/modules/lib\n",
		"shop/lib/src/":                         "",
		"shop/.git/modules/lib/":                "",
		"bare.git/worktrees/main/commondir":     "../..",
		"bare-main/.git":                        "gitdir: ../bare.git/worktrees/main",
		"hidden/.bare/worktrees/main/commondir": "../..",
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
		"moved":        "moved",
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
	gone := filepath.Join(home, "shop/old/part")
	project, there := projectFolder(gone)
	assert.Equal(t, gone, project)
	assert.False(t, there)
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
	db, ctx, root := openTestDB(t), context.Background(), t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	writeTree(t, root, map[string]string{
		"home/": "", "shop/.git/worktrees/fix/commondir": "../..", "shop/web/": "", "shop-fix/.git": "gitdir: ../shop/.git/worktrees/fix",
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
	storeIn(t, db, "later", shop+"-fix", start.Add(5*time.Minute))
	storeIn(t, db, "never", shop+"-other", start.Add(6*time.Minute))
	projects := projectsOf(t, db)
	assert.Equal(t, shop, projects["later"])
	assert.Equal(t, shop+"-other", projects["never"])

	// The name of the project goes with the last session of any of its folders.
	for _, id := range []string{"main", "fix", "later"} {
		require.NoError(t, db.DeleteSession(ctx, id))
	}
	assert.Equal(t, shop, projectsOf(t, db)["web"])
	require.NoError(t, db.DeleteSession(ctx, "web"))
	var left int
	require.NoError(t, db.file.ReadDB().QueryRowContext(ctx, `SELECT count(*) FROM repositories WHERE path LIKE ?`, shop+"%").Scan(&left))
	assert.Equal(t, 1, left, "only the folder that was never seen")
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
