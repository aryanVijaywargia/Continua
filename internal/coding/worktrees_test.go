package coding

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
)

func TestMadeBy(t *testing.T) {
	for command, want := range map[string][2]string{
		"git -C /home/dev/shop worktree add ../fix":                              {"/home/dev/fix", "/home/dev/shop"},
		"cd /home/dev/shop && git worktree add -b fix --detach /srv/fix main":    {"/srv/fix", "/home/dev/shop"},
		"cd /home/dev && git -C shop worktree add ../fix":                        {"/home/dev/fix", "/home/dev/shop"},
		"cd '/home/dev/my shop' && git worktree add ../fix":                      {"/home/dev/fix", "/home/dev/my shop"},
		"git worktree add /home/dev/fix":                                         {}, // The shell can be anywhere.
		"cd ../shop && git worktree add /home/dev/fix":                           {},
		"git -C /home/dev/shop worktree add ../fix | tail -n1":                   {},
		"git -C /home/dev/shop worktree add ../fix || true":                      {},
		"test -d ../fix || git -C /home/dev/shop worktree add ../fix":            {},
		"(cd /home/dev/shop && git log); git worktree add ../fix":                {},
		"git -C /home/dev/shop log && git worktree add ../fix":                   {},
		"cd /home/dev/shop && git worktree add ../fix && cd ../fix && pnpm i":    {},
		"bash -c 'cd /home/dev/shop && git worktree add ../fix'":                 {},
		"cd /home/dev/shop && git worktree add $FIX":                             {},
		"git -C /home/dev/shop worktree list":                                    {},
		"cd /home/dev/shop && git worktree add -b":                               {},
		"cd /home/dev/shop && git commit -m 'add a worktree add command' ../fix": {},
	} {
		worktree, from := madeBy(command)
		assert.Equal(t, want, [2]string{worktree, from}, command)
	}
}

// A worktree that nobody looked at before it was deleted counts for the repository that it is of.
func TestFindProjects_DeletedWorktrees(t *testing.T) {
	ctx := context.Background()
	for name, tt := range map[string]struct {
		files    map[string]string
		commands map[string]string // By the folder of their session.
		worktree string
		// others have sessions too.
		others []string
		remote string
		want   string
	}{
		"the repository knows it": {
			files:    map[string]string{"shop/.git/worktrees/fix/gitdir": "ROOT/away/fix/.git\n"},
			worktree: "away/fix/web", others: []string{"shop"}, want: "shop",
		},
		"a command made it": {
			files: map[string]string{"shop/.git/": "", "docs/.git/": ""}, commands: map[string]string{"shop": "cd ROOT/shop && git worktree add ../shop-fix -b fix"},
			worktree: "shop-fix", others: []string{"docs"}, want: "shop",
		},
		"commands of two repositories made it": {
			files:    map[string]string{"shop/.git/": "", "docs/.git/": ""},
			commands: map[string]string{"shop": "git -C ROOT/shop worktree add ../fix", "docs": "git -C ROOT/docs worktree add ../fix"},
			worktree: "fix", want: "fix",
		},
		"another one beside it": {
			files: map[string]string{
				"shop/.git/worktrees/one/commondir": "../..", ".tool/worktrees/x1/one/.git": "gitdir: ROOT/shop/.git/worktrees/one",
				"shop/.git/worktrees/one/gitdir": "ROOT/.tool/worktrees/x1/one/.git",
			},
			worktree: ".tool/worktrees/x1/two", others: []string{".tool/worktrees/x1/one", "shop"}, want: "shop",
		},
		"two repositories beside it": {
			files: map[string]string{
				"shop/.git/worktrees/one/commondir": "../..", ".tool/worktrees/x1/one/.git": "gitdir: ROOT/shop/.git/worktrees/one",
				"shop/.git/worktrees/one/gitdir":    "ROOT/.tool/worktrees/x1/one/.git",
				"docs/.git/worktrees/two/commondir": "../..", ".tool/worktrees/x1/two/.git": "gitdir: ROOT/docs/.git/worktrees/two",
				"docs/.git/worktrees/two/gitdir": "ROOT/.tool/worktrees/x1/two/.git",
			},
			worktree: ".tool/worktrees/x1/three", others: []string{".tool/worktrees/x1/one", ".tool/worktrees/x1/two"},
			want: ".tool/worktrees/x1/three",
		},
		"the name comes first":  {files: map[string]string{"shop/.git/": ""}, worktree: ".tool/worktrees/shop/fix", others: []string{"shop"}, want: "shop"},
		"the name comes last":   {files: map[string]string{"shop/.git/": ""}, worktree: ".codex/worktrees/83fa/shop", others: []string{"shop"}, want: "shop"},
		"a branch has the name": {files: map[string]string{"docs/.git/": ""}, worktree: ".tool/worktrees/shop/docs", others: []string{"docs"}, want: ".tool/worktrees/shop/docs"},
		"in a repository":       {files: map[string]string{"shop/.git/": ""}, worktree: "shop/.tool/worktrees/x1/web", others: []string{"shop"}, want: "shop"},
		"in one repository, and with the name of another": {
			files:    map[string]string{"shop/.git/": "", "docs/.git/": ""},
			worktree: "shop/.tool/worktrees/docs/web", others: []string{"shop", "docs"}, want: "shop/.tool/worktrees/docs/web",
		},
		"another one beside it, and the name of another": {
			files: map[string]string{
				"shop/.git/worktrees/one/commondir": "../..", ".tool/worktrees/docs/one/.git": "gitdir: ROOT/shop/.git/worktrees/one", "docs/.git/": "",
				"shop/.git/worktrees/one/gitdir": "ROOT/.tool/worktrees/docs/one/.git",
			},
			worktree: ".tool/worktrees/docs/two", others: []string{".tool/worktrees/docs/one", "docs"}, want: ".tool/worktrees/docs/two",
		},
		"another one beside it for Codex": {
			files: map[string]string{
				"shop/.git/worktrees/one/commondir": "../..", ".codex/worktrees/x1/shop/.git": "gitdir: ROOT/shop/.git/worktrees/one",
				"shop/.git/worktrees/one/gitdir": "ROOT/.codex/worktrees/x1/shop/.git",
			},
			worktree: ".codex/worktrees/x1/docs", others: []string{".codex/worktrees/x1/shop"}, want: ".codex/worktrees/x1/docs",
		},
		"in a folder without Git": {files: map[string]string{"work/": ""}, worktree: "work/.tool/worktrees/api/fix", others: []string{"work"}, want: "work/.tool/worktrees/api/fix"},
		"in a worktree that is there": {
			files:    map[string]string{"shop/.git/worktrees/fix/gitdir": "ROOT/fix/.git\n", "fix/": ""},
			worktree: "fix/other", others: []string{"shop"}, want: "fix/other",
		},
		"a deleted folder has the name too": {
			files: map[string]string{"b/shop/.git/": ""}, worktree: ".tool/worktrees/shop/fix", others: []string{"a/shop", "b/shop"}, want: ".tool/worktrees/shop/fix",
		},
		"a worktree of a deleted worktree": {
			files: map[string]string{"shop/.git/": ""}, commands: map[string]string{"shop": "git -C ROOT/shop worktree add ../shop-1", "shop-1": "git -C ROOT/shop-1 worktree add ../shop-1-2"},
			worktree: "shop-1-2", want: "shop",
		},
		"two have the name": {
			files: map[string]string{"a/shop/.git/": "", "b/shop/.git/": ""}, worktree: ".tool/worktrees/shop/fix",
			others: []string{"a/shop", "b/shop"}, want: ".tool/worktrees/shop/fix",
		},
		"the name of a folder without Git": {files: map[string]string{"shop/": ""}, worktree: ".tool/worktrees/shop/fix", others: []string{"shop"}, want: ".tool/worktrees/shop/fix"},
		"another address": {
			files:    map[string]string{"shop/.git/config": "[remote \"origin\"]\n\turl = https://example.com/sample/shop.git\n"},
			worktree: ".tool/worktrees/shop/fix", others: []string{"shop"}, remote: "https://example.com/other/shop.git", want: ".tool/worktrees/shop/fix",
		},
		"no worktree": {files: map[string]string{"shop/.git/": ""}, worktree: "old/shop", others: []string{"shop"}, want: "old/shop"},
	} {
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t)
			root, err := os.MkdirTemp(realTempDir(t), "w")
			require.NoError(t, err)
			for file, text := range tt.files {
				writeTree(t, root, map[string]string{file: strings.ReplaceAll(text, "ROOT", root)})
			}
			for folder, command := range tt.commands {
				h := day(3, folder).sh(strings.ReplaceAll(command, "ROOT", root), "", agentlog.OK)
				h.Folder = filepath.Join(root, folder)
				store(t, db, mainFile("command-"+folder), &h.Batch)
			}
			for _, folder := range tt.others {
				inFolder(t, db, filepath.Join(root, folder), 4, folder)
			}
			h := day(5, "fix").answer(1)
			h.Folder, h.Remote = filepath.Join(root, tt.worktree), tt.remote
			store(t, db, codexFile("fix"), &h.Batch)
			require.NoError(t, db.FindProjects(ctx, nil))
			row, err := db.q.ProjectOf(ctx, repositoryID(filepath.Join(root, tt.worktree)))
			require.NoError(t, err)
			assert.Equal(t, repositoryID(filepath.Join(root, tt.want)), *row)
		})
	}
}

// The user can have said something else, and a name alone gives an agent no more than it had.
func TestFindProjects_DeletedWorktreeOfTheUser(t *testing.T) {
	ctx := context.Background()
	for name, change := range map[string]func(t *testing.T, db *DB, main, worktree string){
		"joined with another one": func(t *testing.T, db *DB, _, worktree string) {
			inFolder(t, db, "/home/dev/docs", 2, "docs")
			require.NoError(t, db.AnswerSame(ctx, repositoryID(worktree), repositoryID("/home/dev/docs"), true))
		},
		"only one is allowed": func(t *testing.T, db *DB, main, _ string) {
			require.NoError(t, db.forbidAll(ctx))
			require.NoError(t, db.allowProject(ctx, []agentlog.Agent{agentlog.ClaudeCode}, main, 1))
		},
	} {
		db, root := openTestDB(t), realTempDir(t)
		root, err := os.MkdirTemp(root, "w")
		require.NoError(t, err)
		main, worktree := filepath.Join(root, "shop"), filepath.Join(root, ".tool/worktrees/shop/fix")
		writeTree(t, root, map[string]string{"shop/.git/": ""})
		inFolder(t, db, main, 4, "shop")
		inFolder(t, db, worktree, 5, "fix")
		change(t, db, main, worktree)
		require.NoError(t, db.FindProjects(ctx, nil))
		row, err := db.q.ProjectOf(ctx, repositoryID(worktree))
		require.NoError(t, err)
		assert.Equal(t, repositoryID(worktree), *row, name)
	}
}

// A repository whose path went away can be the one of the worktree just as well.
func TestFindProjects_DeletedWorktreeOfALostRepository(t *testing.T) {
	ctx := context.Background()
	db, root := openTestDB(t), realTempDir(t)
	worktree := filepath.Join(root, ".tool/worktrees/shop/fix")
	writeTree(t, root, map[string]string{"b/shop/.git/": ""})
	inFolder(t, db, "/home/dev/a/shop", 200, "a")
	inFolder(t, db, filepath.Join(root, "b/shop"), 4, "b")
	inFolder(t, db, worktree, 5, "fix")
	require.NoError(t, db.ExpireText(ctx))
	require.NoError(t, db.FindProjects(ctx, nil))
	row, err := db.q.GetFolder(ctx, repositoryID(worktree))
	require.NoError(t, err)
	assert.Equal(t, row.ID, *row.Project)

	require.NoError(t, db.FindProjects(ctx, map[string]string{repositoryID("/home/dev/a/shop"): "/home/dev/a/shop"}))
	row, err = db.q.GetFolder(ctx, row.ID)
	require.NoError(t, err)
	assert.Equal(t, row.ID, *row.Project, "two repositories have the name")
}

// unreadable is the history of an agent that the user did not allow.
type unreadable struct {
	agentlog.History
	t *testing.T
}

func (unreadable) Agent() agentlog.Agent { return agentlog.Codex }

func (u unreadable) Files(bool) ([]agentlog.File, error) {
	u.t.Error("this opens the files")
	return nil, nil
}

// The path of an old folder goes away with its text, but the history file still says it.
func TestImporter_DeletedWorktreeOfAnOldSession(t *testing.T) {
	ctx := context.Background()
	root, histories := realTempDir(t), t.TempDir()
	main, worktree := filepath.Join(root, "shop"), filepath.Join(root, ".tool/worktrees/shop/fix")
	writeTree(t, root, map[string]string{"shop/.git/": ""})
	prompt := func(folder string, at time.Time) string {
		return fmt.Sprintf(`{"type":"user","uuid":"p","timestamp":%q,"cwd":%q,"version":"2.1.0","message":{"role":"user","content":"do it"}}`+"\n", at.Format(time.RFC3339), folder)
	}
	writeTree(t, histories, map[string]string{
		"shop/a.jsonl": prompt(main, time.Now()),
		"fix/b.jsonl":  prompt(worktree, time.Now().AddDate(0, 0, -200)),
	})
	db := openTestDB(t)
	require.NoError(t, db.setConsents(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{}, 1))
	im := newImporter(db, []agentlog.History{claudecode.NewHistory(histories)})
	im.ask = true
	im.expiredAt = time.Now()
	importOnce(t, im)
	require.NoError(t, db.ExpireText(ctx))
	row, err := db.q.GetFolder(ctx, repositoryID(worktree))
	require.NoError(t, err)
	require.Nil(t, row.Path, "the session is old")
	require.Equal(t, row.ID, *row.Project)

	im.expiredAt = time.Time{}
	importOnce(t, im)
	row, err = db.q.GetFolder(ctx, repositoryID(worktree))
	require.NoError(t, err)
	assert.Equal(t, repositoryID(main), *row.Project)
	assert.Nil(t, row.Path)

	im.histories = append(im.histories, unreadable{t: t})
	none, err := im.oldFolders(ctx, &Permission{})
	require.NoError(t, err)
	assert.Empty(t, none, "the user takes the permission back")
	require.NoError(t, db.ChangeSettings(ctx, SettingsChange{HideText: ptr(true)}))
	none, err = im.oldFolders(ctx, &Permission{Agents: []agentlog.Agent{agentlog.ClaudeCode}})
	require.NoError(t, err)
	assert.Empty(t, none)
}

// All copies and worktrees that Git itself makes are one project, also of a repository without files.
func TestFindProjects_RealRepositories(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	t.Setenv("HOME", filepath.Join(root, "home"))
	const address = "https://example.com/sample/shop.git"
	git := func(in string, args ...string) {
		t.Helper()
		args = append([]string{"-C", filepath.Join(root, in), "-c", "user.name=a", "-c", "user.email=a@example.com", "-c", "commit.gpgsign=false"}, args...)
		said, err := exec.CommandContext(ctx, "git", args...).CombinedOutput()
		require.NoError(t, err, "%s", said)
	}
	writeTree(t, root, map[string]string{"home/": "", "shop/": "", "hidden/": "", "other/": "", "mono/": ""})
	git("shop", "init", "-q")
	git("shop", "commit", "-q", "--allow-empty", "-m", "first")
	git("", "clone", "-q", "shop", "copy")
	git("", "clone", "-q", "--bare", "shop", "bare.git")
	git("", "clone", "-q", "--bare", "shop", "hidden/.bare")
	writeTree(t, root, map[string]string{"hidden/.git": "gitdir: ./.bare\n"})
	git("shop", "remote", "add", "origin", address)
	for _, clone := range []string{"copy", "bare.git", "hidden"} {
		git(clone, "remote", "set-url", "origin", address)
	}
	git("shop", "worktree", "add", "-q", "../shop-fix")
	git("shop", "worktree", "add", "-q", "../shop-old")
	git("shop", "worktree", "add", "-q", "../before")
	git("shop", "worktree", "move", "../before", "../shop-moved")
	git("copy", "worktree", "add", "-q", "../copy-fix")
	git("bare.git", "worktree", "add", "-q", "../bare-fix")
	git("hidden", "worktree", "add", "-q", "fix")
	require.NoError(t, os.RemoveAll(filepath.Join(root, "shop-old")))
	git("mono", "init", "-q")
	for _, name := range []string{"lib", "sparse"} {
		git("mono", "-c", "protocol.file.allow=always", "submodule", "add", "-q", "../shop", name)
		git("mono/"+name, "remote", "set-url", "origin", address)
	}
	git("mono/sparse", "sparse-checkout", "set", "docs")
	git("other", "init", "-q")

	all := []string{"shop", "shop-fix", "shop-old", "shop-moved", "copy", "copy-fix", "bare-fix", "hidden", "hidden/fix", "mono/lib", "mono/sparse"}
	for i, folder := range append(all, "other") {
		inFolder(t, db, filepath.Join(root, folder), 20-i, folder)
	}
	require.NoError(t, db.FindProjects(ctx, nil))
	projects, err := db.Projects(ctx)
	require.NoError(t, err)
	require.Len(t, projects, 2)
	assert.Equal(t, filepath.Join(root, "other"), projects[0].Repository.Path)
	assert.Equal(t, len(all), projects[1].Sessions)
}

// The address of a repository without files changes with the one that its worktrees say.
func TestFindProjects_AddressOfABareRepository(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	config := func(name string) string {
		return "[remote \"origin\"]\n\turl = https://example.com/sample/" + name + ".git\n"
	}
	writeTree(t, root, map[string]string{
		"bare.git/config": config("shop"), "bare.git/worktrees/fix/commondir": "../..", "bare.git/worktrees/fix/gitdir": root + "/fix/.git",
		"fix/.git": "gitdir: " + root + "/bare.git/worktrees/fix",
	})
	inFolder(t, db, filepath.Join(root, "fix"), 3, "a")
	inFolder(t, db, filepath.Join(root, "bare.git"), 2, "b")
	address := func() string {
		row, err := db.q.GetFolder(ctx, repositoryID(filepath.Join(root, "bare.git")))
		require.NoError(t, err)
		return deref(row.Remote)
	}
	assert.Equal(t, remoteID("https://example.com/sample/shop.git"), address())
	writeTree(t, root, map[string]string{"bare.git/config": config("docs")})
	db.folders = &folders{}
	require.NoError(t, db.FindProjects(ctx, nil))
	assert.Equal(t, remoteID("https://example.com/sample/docs.git"), address())
}

// Git doesn't note that somebody moved a worktree without it, and then nothing tells the worktree from a
// folder that only says that it is one.
func TestProjectFolder_WorktreeMovedWithoutGit(t *testing.T) {
	root := realTempDir(t)
	writeTree(t, root, map[string]string{
		"shop/.git/worktrees/fix/commondir": "../..", "shop/.git/worktrees/fix/gitdir": root + "/fix/.git\n", "fix/.git": "gitdir: " + root + "/shop/.git/worktrees/fix",
	})
	assert.Equal(t, root+"/shop", ProjectFolder(root+"/fix"))
	require.NoError(t, os.Rename(root+"/fix", root+"/moved"))
	assert.Equal(t, root+"/moved", ProjectFolder(root+"/moved"))
	writeTree(t, root, map[string]string{"shop/.git/worktrees/fix/gitdir": root + "/moved/.git\n"}) // As git worktree repair does.
	assert.Equal(t, root+"/shop", ProjectFolder(root+"/moved"))
}

// Several bare repositories can be hidden in one folder, and it has the address of none.
func TestFindProjects_TwoHiddenRepositories(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	files := map[string]string{}
	for _, name := range []string{"a", "b"} {
		git := "all/." + name + ".git/"
		files[git+"config"] = "[remote \"origin\"]\n\turl = https://example.com/sample/" + name + ".git\n"
		files[git+"worktrees/fix/commondir"], files[git+"worktrees/fix/gitdir"] = "../..", root+"/all/"+name+"/.git"
		files["all/"+name+"/.git"] = "gitdir: ../." + name + ".git/worktrees/fix"
	}
	writeTree(t, root, files)
	inFolder(t, db, root+"/all/a", 4, "a")
	inFolder(t, db, root+"/all/b", 3, "b")
	inFolder(t, db, writeRepository(t, root+"/b", "https://example.com/sample/b.git"), 2, "copy")
	require.NoError(t, db.FindProjects(ctx, nil))
	projects, err := db.Projects(ctx)
	require.NoError(t, err)
	assert.Len(t, projects, 2)
	row, err := db.q.GetFolder(ctx, repositoryID(root+"/all"))
	require.NoError(t, err)
	assert.Nil(t, row.Remote)
}

// A worktree of a bare repository beside a normal one says nothing about the address of that one.
func TestFindProjects_TwoRepositoriesInOneFolder(t *testing.T) {
	db, ctx, root := openTestDB(t), context.Background(), realTempDir(t)
	config := func(name string) string {
		return "[remote \"origin\"]\n\turl = https://example.com/sample/" + name + ".git\n"
	}
	files := map[string]string{"shop/.git/config": config("shop"), "shop/.bare/config": config("docs")}
	for i := range 6 { // The rows come in the order of their ids.
		name := fmt.Sprintf("fix-%d", i)
		files["shop/.bare/worktrees/"+name+"/commondir"], files["shop/.bare/worktrees/"+name+"/gitdir"] = "../..", root+"/"+name+"/.git"
		files[name+"/.git"] = "gitdir: " + root + "/shop/.bare/worktrees/" + name
	}
	writeTree(t, root, files)
	inFolder(t, db, root+"/shop", 9, "shop")
	for i := range 6 {
		inFolder(t, db, fmt.Sprintf("%s/fix-%d", root, i), 8-i, fmt.Sprint(i))
	}
	require.NoError(t, db.FindProjects(ctx, nil))
	row, err := db.q.GetFolder(ctx, repositoryID(root+"/shop"))
	require.NoError(t, err)
	assert.Equal(t, remoteID("https://example.com/sample/shop.git"), deref(row.Remote))
}
