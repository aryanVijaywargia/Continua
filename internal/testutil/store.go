package testutil

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// NewStore returns the store that a test of store.Store runs on. By default it is a
// SQLite store on a new file in a temp directory, which the test closes and removes.
// CONTINUA_TEST_STORE=postgres selects the Postgres store on TEST_DATABASE_URL (#452).
func NewStore(t *testing.T) store.Store {
	t.Helper()
	s, _ := newStore(t)
	return s
}

// NewStoreAndExec returns NewStore's store and a function that runs a statement on its
// database, for the columns that no store.Tx method writes, such as the engine columns
// of a trace. The statement names its arguments $1, $2 and so on, in order.
func NewStoreAndExec(t *testing.T) (s store.Store, exec func(query string, args ...any)) {
	t.Helper()
	ctx := context.Background()
	s, path := newStore(t)
	if pgStore, ok := s.(*pg.Store); ok {
		return s, func(query string, args ...any) {
			_, err := pgStore.Pool().Exec(ctx, query, args...)
			require.NoError(t, err)
		}
	}
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return s, func(query string, args ...any) {
		_, err := db.ExecContext(ctx, query, args...)
		require.NoError(t, err)
	}
}

// newStore returns the store of NewStore, and the path of its file on SQLite.
func newStore(t *testing.T) (s store.Store, path string) {
	t.Helper()
	switch kind := os.Getenv("CONTINUA_TEST_STORE"); kind {
	case "", "sqlite":
		path := filepath.Join(t.TempDir(), "continua.db")
		s, err := sqlite.Open(context.Background(), path)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, s.Close()) })
		return s, path
	case "postgres":
		require.NotEmpty(t, os.Getenv("TEST_DATABASE_URL"), "CONTINUA_TEST_STORE=postgres needs TEST_DATABASE_URL")
		return pg.New(TestDB(t)), ""
	default:
		t.Fatalf("CONTINUA_TEST_STORE=%q: want sqlite or postgres", kind)
		return nil, ""
	}
}

// The fixtures below write rows the way ingest does: each in its own write transaction
// through store.Tx.

// CreateProject creates a project with a unique name.
func CreateProject(t *testing.T, s store.Store) store.Project {
	t.Helper()
	project, err := s.CreateProject(context.Background(), UniqueID("project"))
	require.NoError(t, err)
	return project
}

// UpsertSession writes the session context of the session with externalID.
func UpsertSession(
	t *testing.T, s store.Store, projectID uuid.UUID, externalID string, params store.SessionContextParams,
) store.Session {
	t.Helper()
	ctx := context.Background()
	var session store.Session
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) (err error) {
		session, err = tx.UpsertSessionContext(ctx, projectID, externalID, params)
		return err
	}))
	return session
}

// UpsertTrace writes one trace record and returns the stored trace. A record without a
// status is running, as ingest sends it.
func UpsertTrace(t *testing.T, s store.Store, params *store.UpsertTraceParams) store.Trace {
	t.Helper()
	ctx := context.Background()
	if params.Status == "" {
		params.Status = "running"
	}
	var trace store.Trace
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) (err error) {
		trace, err = tx.UpsertTrace(ctx, params)
		return err
	}))
	return trace
}

// UpsertSpan writes one span record and recomputes the totals of its trace.
func UpsertSpan(t *testing.T, s store.Store, params *store.UpsertSpanParams) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
		if err := tx.UpsertSpan(ctx, params); err != nil {
			return err
		}
		return tx.RollupTrace(ctx, params.TraceID)
	}))
}

// InsertSpanEvent writes one event and returns its id.
func InsertSpanEvent(t *testing.T, s store.Store, params *store.InsertSpanEventParams) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	var id uuid.UUID
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) (err error) {
		id, err = tx.InsertSpanEvent(ctx, params)
		return err
	}))
	return id
}

// TraceByExternalID reads the trace with the external id traceID in the project.
func TraceByExternalID(t *testing.T, s store.Store, projectID uuid.UUID, traceID string) store.TraceRead {
	t.Helper()
	traces, err := s.ListTraces(context.Background(), store.BoundScope(projectID), 1000, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	for i := range traces {
		if traces[i].TraceID == traceID {
			return traces[i]
		}
	}
	t.Fatalf("project %s has no trace %q", projectID, traceID)
	return store.TraceRead{}
}
