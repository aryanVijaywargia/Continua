package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
)

// A writer that gives up waiting for the write lock gets a *store.ConflictError, which
// ingest retries; another error passes unchanged.
func TestConflictOrErrMapsBusy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "continua.db")
	open := func(busyTimeout string) *sql.DB {
		db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout("+busyTimeout+")&_pragma=journal_mode(WAL)&_txlock=immediate")
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		return db
	}
	holder, err := open("5000").BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, holder.Rollback()) }()

	_, err = open("0").BeginTx(ctx, nil)
	require.Error(t, err)
	var conflict *store.ConflictError
	require.ErrorAs(t, conflictOrErr(err), &conflict)
	assert.Equal(t, "SQLITE_BUSY", conflict.Code)

	other := errors.New("other")
	assert.Equal(t, other, conflictOrErr(other))
}

// Open configures each connection pool, and a second Close returns the first one's
// result instead of panicking.
func TestOpenConfiguresTheConnections(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)

	tests := []struct {
		db     *sql.DB
		pragma string
		want   string
	}{
		{s.write, "journal_mode", "wal"},
		{s.write, "synchronous", "2"}, // FULL: an acknowledged commit survives an OS crash
		{s.write, "checkpoint_fullfsync", "1"},
		{s.write, "foreign_keys", "1"},
		{s.write, "busy_timeout", "5000"},
		{s.read, "query_only", "1"},
		{s.read, "busy_timeout", "5000"},
	}
	for _, tt := range tests {
		var got string
		require.NoError(t, tt.db.QueryRowContext(ctx, "PRAGMA "+tt.pragma).Scan(&got))
		assert.Equal(t, tt.want, got, tt.pragma)
	}

	require.NoError(t, s.Close())
	require.NoError(t, s.Close())
}

// fileURI escapes the characters that a file: URI gives a meaning ('?', '#', '%') and a
// Windows path's backslashes; SQLite decodes each %HH back to its byte. The URI of a
// Windows path is the same on every OS, so this runs everywhere.
func TestFileURI(t *testing.T) {
	t.Parallel()
	tests := []struct{ path, want string }{
		{`C:\Users\me\.continua\continua.db`, `file:C:%5CUsers%5Cme%5C.continua%5Ccontinua.db`},
		{`C:\Users\Jo Doe\a?b#c%d.db`, `file:C:%5CUsers%5CJo%20Doe%5Ca%3Fb%23c%25d.db`},
		{"/home/me/.continua/continua.db", "file:/home/me/.continua/continua.db"},
	}
	for _, tt := range tests {
		got := fileURI(tt.path)
		assert.Equal(t, tt.want, got)
		decoded, err := url.PathUnescape(strings.TrimPrefix(got, "file:"))
		require.NoError(t, err)
		assert.Equal(t, tt.path, decoded)
	}
}
