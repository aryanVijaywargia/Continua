package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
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
