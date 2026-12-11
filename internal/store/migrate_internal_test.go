package store

import (
	"errors"
	"testing"

	"github.com/golang-migrate/migrate/v4/database"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
)

// migrationVersion answers Version the way a migrator does.
type migrationVersion struct {
	version uint
	dirty   bool
}

func (v migrationVersion) Version() (uint, bool, error) { return v.version, v.dirty, nil }

// golang-migrate puts the whole migration file in the error of a failed migration,
// before the database's message. migrateUp reports the failed version, golang-migrate's
// own message, and the database's message instead.
func TestWithoutMigrationSQLKeepsTheMessagesAndDropsTheSQL(t *testing.T) {
	t.Parallel()

	pgErr := &pgconn.PgError{Severity: "ERROR", Code: "P0001", Message: "1 async ingest batch is not ingested"}
	sql := []byte("DO $$ BEGIN RAISE EXCEPTION 'x'; END $$; DROP TABLE ingest_batch_payloads;")
	failed := migrationVersion{version: 27, dirty: true}
	clean := migrationVersion{version: 26}
	lockErr := &database.Error{OrigErr: errors.New("canceled"), Err: "try lock failed", Query: []byte("SELECT 1")}
	noMessage := &database.Error{OrigErr: errors.New("conn closed"), Query: []byte("SELECT 1")}
	other := errors.New("no migration found for version 30")

	for name, tc := range map[string]struct {
		version migrationVersion
		err     error
		want    string
	}{
		"failed migration": {
			version: failed,
			err:     database.Error{OrigErr: pgErr, Err: "migration failed", Query: sql},
			want:    "version 27: migration failed: ERROR: 1 async ingest batch is not ingested (SQLSTATE P0001)",
		},
		"lock error":  {version: clean, err: lockErr, want: "try lock failed: canceled"},
		"no message":  {version: clean, err: noMessage, want: noMessage.Error()},
		"other error": {version: clean, err: other, want: other.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := withoutMigrationSQL(tc.version, tc.err)
			assert.Equal(t, tc.want, got.Error())
			assert.NotContains(t, got.Error(), "DROP TABLE")
		})
	}
	assert.ErrorIs(t, withoutMigrationSQL(failed, database.Error{OrigErr: pgErr, Err: "migration failed", Query: sql}), pgErr)
}
