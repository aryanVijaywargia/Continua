package sqlite_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	moderncsqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/db/schema"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

// The tests of the SQLite queries in db/platform/queries/sqlite (#450). Each runs the
// generated code on a new temp file with the platform baseline.

// t0 is a time in microseconds since the Unix epoch, the unit of every time column.
var t0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMicro()

// newFile returns a new temp file with the platform baseline applied.
func newFile(t *testing.T) *sql.DB {
	t.Helper()
	db := openFile(t, filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, sqlite.Migrate(context.Background(), db, "platform", schema.Platform))
	return db
}

// newQueries returns the queries on a new file, and the file for the raw reads and
// writes of a test.
func newQueries(t *testing.T) (*platformsqlite.Queries, *sql.DB) {
	t.Helper()
	db := newFile(t)
	return platformsqlite.New(db), db
}

func newID() uuid.UUID {
	return uuid.Must(uuid.NewV7())
}

func createProject(t *testing.T, q *platformsqlite.Queries, name string, createdAt int64) platformsqlite.Project {
	t.Helper()
	project, err := q.CreateProject(context.Background(), platformsqlite.CreateProjectParams{
		ID: newID(), Name: name, Now: createdAt,
	})
	require.NoError(t, err)
	return project
}

func insertTrace(t *testing.T, db *sql.DB, projectID uuid.UUID, sessionID *uuid.UUID) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO traces (id, project_id, session_id, trace_id, server_received_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		newID(), projectID, sessionID, newID().String(), t0, t0, t0)
	require.NoError(t, err)
}

// assertUniqueViolation checks that err is the error a store maps to a taken key.
func assertUniqueViolation(t *testing.T, err error) {
	t.Helper()
	var sqliteErr *moderncsqlite.Error
	require.True(t, errors.As(err, &sqliteErr), "want a SQLite error, got %v", err)
	assert.Equal(t, sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqliteErr.Code())
}

// assertJSONEqual compares two JSON documents with their numbers as text, so a number
// that lost digits or a boolean stored as 1 does not compare equal.
func assertJSONEqual(t *testing.T, want, got string) {
	t.Helper()
	decode := func(doc string) any {
		decoder := json.NewDecoder(strings.NewReader(doc))
		decoder.UseNumber()
		var value any
		require.NoError(t, decoder.Decode(&value), doc)
		return value
	}
	assert.Equal(t, decode(want), decode(got), "got %s", got)
}
