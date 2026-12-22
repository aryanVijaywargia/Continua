package coding

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
)

func TestCheckups(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	now := time.Now()
	require.ErrorIs(t, db.SaveSummary(ctx, "shop", "x"), ErrNotFound)
	last, err := db.Checkup(ctx, "shop")
	require.NoError(t, err)
	assert.Nil(t, last)

	add := func(at time.Time, claims ...string) *Checkup {
		before, err := db.AddCheckup(ctx, "shop", claims, at)
		require.NoError(t, err)
		return before
	}
	assert.Nil(t, add(now.AddDate(0, 0, -100), "a"))
	require.NoError(t, db.SaveSummary(ctx, "shop", "Old."))
	before := add(now.Add(-2*time.Hour), "a", "b")
	assert.Equal(t, []string{"a"}, before.Claims)
	assert.Equal(t, "Old.", before.Summary)
	assert.Equal(t, []string{"a"}, add(now, "b").Claims, "within a day it is the same check-up")
	require.NoError(t, db.SaveSummary(ctx, "shop", "The key is ghp_abcdefghijklmnopqrstuvwxyz0123456789."))
	last, err = db.Checkup(ctx, "shop")
	require.NoError(t, err)
	assert.Equal(t, []string{"b"}, last.Claims)
	assert.WithinDuration(t, now.Add(-2*time.Hour), last.At, time.Second)
	assert.Contains(t, last.Summary, "The key is")
	assert.NotContains(t, last.Summary, "ghp_")

	// A summary goes away with the other text.
	require.NoError(t, db.ExpireText(ctx))
	stored, err := db.checkups(ctx, "shop")
	require.NoError(t, err)
	assert.Empty(t, stored[1].Summary)
	assert.NotEmpty(t, stored[0].Summary)
	require.NoError(t, db.ChangeSettings(ctx, SettingsChange{HideText: ptr(true)}))
	last, err = db.Checkup(ctx, "shop")
	require.NoError(t, err)
	assert.Empty(t, last.Summary)
	require.ErrorIs(t, db.SaveSummary(ctx, "shop", "x"), ErrTextHidden)
}

// What an agent wrote about a project can be about a session that the user deletes.
func TestDeleteSession_ClearsTheCheckups(t *testing.T) {
	ctx, db := context.Background(), openTestDB(t)
	store(t, db, mainFile("a"), &newHistory("/home/dev/shop", start).prompt("one").Batch)
	store(t, db, mainFile("b"), &newHistory("/home/dev/shop", start).prompt("two").Batch)
	store(t, db, mainFile("c"), &newHistory("/home/dev/blog", start).prompt("three").Batch)
	shop, blog := repositoryID("/home/dev/shop"), repositoryID("/home/dev/blog")
	for _, project := range []string{shop, blog} {
		_, err := db.AddCheckup(ctx, project, []string{"claim"}, time.Now())
		require.NoError(t, err)
		require.NoError(t, db.SaveSummary(ctx, project, "About it."))
	}
	last := func(project string) *Checkup {
		checkup, err := db.Checkup(ctx, project)
		require.NoError(t, err)
		return checkup
	}
	require.NoError(t, db.DeleteSession(ctx, "a"))
	assert.Empty(t, last(shop).Summary)
	assert.Equal(t, []string{"claim"}, last(shop).Claims)
	require.NoError(t, db.DeleteSession(ctx, "b"))
	assert.Nil(t, last(shop))
	assert.Equal(t, "About it.", last(blog).Summary)
}

// slowHistory calls before each time that a file is read.
type slowHistory struct {
	*claudecode.History
	before func(file string)
}

func (h *slowHistory) NewReader(source *agentlog.Source, state string, stored agentlog.Stored) (agentlog.Reader, error) {
	h.before(source.SessionID)
	return h.History.NewReader(source, state, stored)
}

// allowedShop is a file for one project, with a history that has these sessions of it.
func allowedShop(t *testing.T, sessions ...string) (db *DB, files, root string) {
	t.Helper()
	root, files = realTempDir(t), t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	writeTree(t, root, map[string]string{"home/": "", "shop/.git/": "", "blog/.git/": ""})
	for _, name := range sessions {
		sessionIn(t, files, name, root+"/shop")
	}
	db = openTestDB(t)
	require.NoError(t, db.setConsents(context.Background(), nil, SettingsChange{}, 1))
	require.NoError(t, db.allowProject(context.Background(), []agentlog.Agent{agentlog.ClaudeCode}, ProjectFolder(root+"/shop"), 1))
	return db, files, root
}

func sessionCount(t *testing.T, db *DB) int {
	t.Helper()
	sessions, err := db.allSessions(context.Background())
	require.NoError(t, err)
	return len(sessions)
}

// A call that has no time still gets on, and the next one goes on from there.
func TestReadAllowed_GoesOn(t *testing.T) {
	ctx := context.Background()
	db, files, root := allowedShop(t, "a", "b", "c")
	sessionIn(t, files, "d", root+"/blog")
	calls := 0
	for more := true; more; calls++ {
		require.Less(t, calls, 10)
		var err error
		_, more, err = db.ReadAllowed(ctx, 0, claudecode.NewHistory(files))
		require.NoError(t, err)
	}
	assert.Greater(t, calls, 1)
	assert.Equal(t, 3, sessionCount(t, db))
}

// The user can take the yes back while another process reads.
func TestReadAllowed_StopsWithoutThePermission(t *testing.T) {
	ctx := context.Background()
	db, files, _ := allowedShop(t, "a", "b", "c")
	read := 0
	history := &slowHistory{claudecode.NewHistory(files), func(string) {
		if read++; read == 2 {
			require.NoError(t, db.forbidProject(ctx, repositoryID(ProjectFolder(os.Getenv("HOME")+"/../shop"))))
		}
	}}
	_, _, err := db.ReadAllowed(ctx, time.Minute, history)
	require.ErrorIs(t, err, ErrNoConsent)
	assert.Equal(t, 2, read)
	assert.Equal(t, 1, sessionCount(t, db))
	_, _, err = db.ReadAllowed(ctx, time.Minute, history)
	require.ErrorIs(t, err, ErrNoConsent)
}

// Another project whose permission goes away does not stop this one.
func TestReadAllowed_GoesOnWithTheOthers(t *testing.T) {
	ctx := context.Background()
	db, files, root := allowedShop(t, "a", "b")
	sessionIn(t, files, "c", root+"/blog")
	require.NoError(t, db.allowProject(ctx, []agentlog.Agent{agentlog.ClaudeCode}, ProjectFolder(root+"/blog"), 1))
	history := &slowHistory{claudecode.NewHistory(files), func(key string) {
		if err := db.forbidProject(ctx, repositoryID(ProjectFolder(root+"/blog"))); err != nil {
			require.ErrorIs(t, err, ErrNotFound)
		}
	}}
	_, more, err := db.ReadAllowed(ctx, time.Minute, history)
	require.NoError(t, err)
	assert.False(t, more)
	assert.Equal(t, 2, sessionCount(t, db))
}

// What is stored gets too old also when Continua may read nothing any more.
func TestImporter_ExpiresTextWithoutAPermission(t *testing.T) {
	ctx := context.Background()
	db, files, root := allowedShop(t, "a")
	_, _, err := db.ReadAllowed(ctx, time.Minute, claudecode.NewHistory(files))
	require.NoError(t, err)
	require.NoError(t, db.forbidProject(ctx, repositoryID(ProjectFolder(root+"/shop"))))
	stored := func() (count int) {
		require.NoError(t, db.file.ReadDB().QueryRow("SELECT count(*) FROM texts WHERE state = 'stored'").Scan(&count))
		return count
	}
	require.NoError(t, db.write(ctx, func(q *codingsqlite.Queries) error { return q.SetKeepTextDays(ctx, 30) }))
	require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE texts SET at = 1")
		return err
	}))
	require.Positive(t, stored())
	im := newImporter(db, []agentlog.History{claudecode.NewHistory(files)})
	im.ask = true
	_, err = im.once(ctx, true, time.Now().Add(time.Minute))
	require.ErrorIs(t, err, ErrNoConsent)
	assert.Zero(t, stored())
}

// A yes to all sessions of one agent does not change what the user said about the other.
func TestSetConsents_KeepsProjectsOfOtherAgents(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	require.NoError(t, db.allowProject(ctx, []agentlog.Agent{agentlog.ClaudeCode, agentlog.Codex}, "/home/dev/shop", 1))
	require.NoError(t, db.setConsents(ctx, []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{}, 2))
	allowed, err := db.Permission(ctx)
	require.NoError(t, err)
	assert.Equal(t, []agentlog.Agent{agentlog.ClaudeCode}, allowed.Agents)
	assert.Equal(t, map[agentlog.Agent][]string{agentlog.Codex: {repositoryID("/home/dev/shop")}}, allowed.Projects)
}

// While a server reads the same file, the file is not done.
func TestReadAllowed_WaitsForAnotherReader(t *testing.T) {
	ctx := context.Background()
	db, files, _ := allowedShop(t, "a")
	plain, read := claudecode.NewHistory(files), false
	history := &slowHistory{plain, func(string) {
		if !read {
			read = true
			_, err := db.ReadOnce(ctx, plain)
			require.NoError(t, err)
		}
	}}
	progress, more, err := db.ReadAllowed(ctx, 0, history)
	require.NoError(t, err)
	assert.True(t, more)
	assert.Equal(t, []int{1, 0}, []int{progress.FilesTotal, progress.FilesDone})
	progress, more, err = db.ReadAllowed(ctx, 0, history)
	require.NoError(t, err)
	assert.False(t, more)
	assert.Equal(t, 1, progress.FilesDone)
}

// What another project has does not stop the check-up, and a process of an agent with other
// folders does not say that the files are gone.
func TestReadAllowed_OtherFolders(t *testing.T) {
	ctx := context.Background()
	db, files, root := allowedShop(t, "a")
	loop := filepath.Join(files, "-home-dev-merger", "loop.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(loop), 0o700))
	require.NoError(t, os.Symlink(loop, loop))
	// This one worked in the shop, for a session of the blog.
	sessionIn(t, files, "other", root+"/blog")
	folders := strings.ReplaceAll(root, "/", "-")
	subagents := filepath.Join(files, folders+"-blog", "other", "subagents")
	require.NoError(t, os.MkdirAll(subagents, 0o700))
	line := strings.ReplaceAll(promptLine("p-sub", 0), "/home/dev/shop", root+"/shop")
	require.NoError(t, os.WriteFile(filepath.Join(subagents, "agent-x.jsonl"), []byte(line+"\n"), 0o600))

	progress, more, err := db.ReadAllowed(ctx, time.Minute, claudecode.NewHistory(files))
	require.NoError(t, err)
	assert.False(t, more)
	assert.Equal(t, 1, progress.FilesTotal)
	require.Equal(t, 1, sessionCount(t, db))

	_, _, err = db.ReadAllowed(ctx, time.Minute, claudecode.NewHistory(t.TempDir()))
	require.NoError(t, err)
	page, err := db.Sessions(ctx, &SessionQuery{Limit: 1})
	require.NoError(t, err)
	assert.False(t, page.Sessions[0].SourceMissing)
}

// The data goes also while the check-up of an agent reads.
func TestService_DeleteAllStopsAnotherReader(t *testing.T) {
	ctx := context.Background()
	names := make([]string, 300)
	for i := range names {
		names[i] = fmt.Sprintf("s%03d", i)
	}
	_, files, root := allowedShop(t, names...)
	path, history := filepath.Join(t.TempDir(), "coding.db"), claudecode.NewHistory(files)
	section := NewService(path, history)
	require.NoError(t, section.AllowProject(ctx, ProjectFolder(root+"/shop")))
	other, err := Open(ctx, path)
	require.NoError(t, err)
	started, ended := make(chan struct{}), make(chan error)
	reads := sync.OnceFunc(func() { close(started) })
	go func() {
		_, _, err := other.ReadAllowed(ctx, time.Minute, &slowHistory{history, func(string) { reads(); time.Sleep(10 * time.Millisecond) }})
		ended <- errors.Join(err, other.Close())
	}()
	<-started
	require.NoError(t, section.DeleteAll(ctx))
	require.ErrorIs(t, <-ended, ErrNoConsent)
	assert.NoFileExists(t, path)
}
