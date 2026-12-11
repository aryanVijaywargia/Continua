package store

import (
	"errors"
	"testing"

	"github.com/golang-migrate/migrate/v4/database"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
)

// golang-migrate puts the whole migration file in the error of a failed migration,
// before the database's message. migrateUp reports the database's message alone.
func TestWithoutMigrationSQLKeepsOnlyTheDatabaseError(t *testing.T) {
	t.Parallel()

	pgErr := &pgconn.PgError{Severity: "ERROR", Code: "P0001", Message: "1 async ingest batch is not ingested"}
	sql := []byte("DO $$ BEGIN RAISE EXCEPTION 'x'; END $$; DROP TABLE ingest_batch_payloads;")
	for name, err := range map[string]error{
		"value":   database.Error{OrigErr: pgErr, Err: "migration failed: x", Query: sql, Line: 1},
		"pointer": &database.Error{OrigErr: pgErr, Query: sql},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := withoutMigrationSQL(err)
			assert.Equal(t, "migration failed: ERROR: 1 async ingest batch is not ingested (SQLSTATE P0001)", got.Error())
			assert.ErrorIs(t, got, pgErr)
		})
	}

	other := errors.New("no migration found for version 30")
	assert.Equal(t, other, withoutMigrationSQL(other))
}
