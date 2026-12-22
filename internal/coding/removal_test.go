package coding

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

// A deleted session leaves no byte of its text, does not come back with the next scan, and
// what another session has a copy of counts there.
func TestDeleteSession(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "coding.db")
	db, err := Open(ctx, path)
	require.NoError(t, err)
	first := batchOf(1, turn{"t1", 1}, turn{"t2", 2})
	first.Texts[0].Text = "do the canary-text"
	store(t, db, mainFile("first"), first)
	store(t, db, subagentFile("first"), &newHistory("/home/dev/shop", start.Add(time.Minute)).prompt("look").answer(5).Batch)
	store(t, db, mainFile("second"), batchOf(1, turn{"t1", 1}, turn{"t2", 2}, turn{"t3", 3}))
	require.Contains(t, sessionLine(t, db, "second"), "turns 1000, 1 requests, 2 steps, 4 inherited")
	require.NotEmpty(t, filesWith(t, path, "canary-text"))

	require.NoError(t, db.DeleteSession(ctx, "first"))
	assert.Empty(t, filesWith(t, path, "canary-text"))
	assert.Contains(t, sessionLine(t, db, "second"), `turns 1110, 3 requests, 6 steps, 0 inherited from ""`)
	_, err = db.Session(ctx, "first")
	require.ErrorIs(t, err, ErrNotFound)
	require.ErrorIs(t, db.DeleteSession(ctx, "first"), ErrNotFound)

	for _, source := range []*agentlog.Source{mainFile("first"), subagentFile("first")} {
		err = db.Import(ctx, source, func(*Update) error { t.Error("the import went on"); return nil })
		require.ErrorIs(t, err, ErrDeleted)
	}
	deleted, err := db.Deleted(ctx)
	require.NoError(t, err)
	assert.Equal(t, Deleted{"key-first": true, "key-first-sub": true}, deleted)
	require.NoError(t, db.Close())
}

// A link to a step has the id of its file. After a deletion it must not open another session.
func TestDeleteSession_IDsDoNotComeBack(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	id := func() (id int64) {
		require.NoError(t, db.file.ReadDB().QueryRow("SELECT max(id) FROM sources").Scan(&id))
		return id
	}
	store(t, db, mainFile("first"), batchOf(1, turn{"t1", 1}))
	first := id()
	require.NoError(t, db.DeleteSession(ctx, "first"))
	store(t, db, mainFile("second"), batchOf(1, turn{"t2", 1}))
	assert.Greater(t, id(), first)
}

// A deletion leaves the same rows as if the session had never been there.
func TestDeleteSession_LeavesTheOthersAsTheyWere(t *testing.T) {
	batches := map[string]*agentlog.Batch{
		"a": batchOf(1, turn{"t1", 1}, turn{"t2", 2}),
		"b": batchOf(1, turn{"t1", 1}, turn{"t2", 2}, turn{"t3", 3}),
		"c": batchOf(1, turn{"t1", 1}, turn{"t2", 2}, turn{"t3", 3}, turn{"t4", 4}),
		"d": batchOf(1, turn{"t1", 1}, turn{"t5", 5}),
	}
	for gone := range batches {
		t.Run(gone, func(t *testing.T) {
			with, without := openTestDB(t), openTestDB(t)
			for _, id := range []string{"a", "b", "c", "d"} {
				store(t, with, mainFile(id), batches[id])
				if id != gone {
					store(t, without, mainFile(id), batches[id])
				}
			}
			require.NoError(t, with.DeleteSession(context.Background(), gone))
			assert.Equal(t, dump(t, without), dump(t, with))
		})
	}
}

func TestExpireText(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "coding.db")
	db, err := Open(ctx, path)
	require.NoError(t, err)
	old := newHistory("/home/dev/oldshop", start.AddDate(0, 0, -40)).prompt("old canary").
		command(&agentlog.Command{Text: "cat canary"}, agentlog.OK, time.Second)
	recent := newHistory("/home/dev/shop", start).prompt("new words").
		command(&agentlog.Command{Text: "cat words"}, agentlog.OK, time.Second)
	store(t, db, mainFile("old"), &old.Batch)
	store(t, db, mainFile("recent"), &recent.Batch)
	before, err := db.Session(ctx, "old")
	require.NoError(t, err)
	assert.Equal(t, "old canary", before.Session.Title, "90 days is the default")

	require.NoError(t, db.ChangeSettings(ctx, SettingsChange{KeepTextDays: ptr(30)}))
	check := func() {
		t.Helper()
		assert.Empty(t, filesWith(t, path, "canary"))
		assert.Empty(t, filesWith(t, path, "/home/dev/oldshop"))
		detail, err := db.Session(ctx, "old")
		require.NoError(t, err)
		assert.Equal(t, "oldshop", detail.Session.Repository.Name, "a list of projects needs names")
		assert.Empty(t, detail.Session.Repository.Path)
		assert.Empty(t, detail.Session.Title)
		assert.Equal(t, before.Session.Steps, detail.Session.Steps)
		text, err := db.RequestText(ctx, detail.Requests[0].ID)
		require.NoError(t, err)
		assert.Equal(t, "expired", text.State)
		detail, err = db.Session(ctx, "recent")
		require.NoError(t, err)
		assert.Equal(t, "new words", detail.Session.Title)
		assert.Equal(t, "shop", detail.Session.Repository.Name)
	}
	check()

	// A file that is read again does not bring the old text back.
	store(t, db, mainFile("old"), &old.Batch)
	require.NoError(t, db.ExpireText(ctx))
	check()
	require.NoError(t, db.Close())
}

// A file can be read again before the daily look for old text. What it held then leaves the
// file too, and a session that goes on brings the path of its repository back.
func TestExpireText_BeforeAFileIsReadAgain(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "coding.db")
	db, err := Open(ctx, path)
	require.NoError(t, err)
	old := newHistory("/home/dev/shop", time.Now().AddDate(0, 0, -40)).prompt("old canary").answer(1)
	store(t, db, mainFile("old"), &old.Batch)
	require.NoError(t, db.file.WithSQLTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE settings SET keep_text_days = 30") // As if ten days passed.
		return err
	}))
	again := newHistory("/home/dev/shop", time.Now().AddDate(0, 0, -40)).prompt("old canary").answer(1)
	store(t, db, mainFile("old"), &again.Batch)
	require.NoError(t, db.ExpireText(ctx))
	assert.Empty(t, filesWith(t, path, "canary"))
	folder := func() string {
		detail, err := db.Session(ctx, "old")
		require.NoError(t, err)
		return detail.Session.Repository.Path
	}
	assert.Empty(t, folder())
	require.NoError(t, db.Import(ctx, mainFile("old"), func(u *Update) error {
		more := agentlog.Batch{Folder: "/home/dev/shop"}
		return u.Apply(&more, 100, &Position{Offset: 200, ModTime: time.Now()})
	}))
	assert.Equal(t, "/home/dev/shop", folder())
	require.NoError(t, db.Close())
}
