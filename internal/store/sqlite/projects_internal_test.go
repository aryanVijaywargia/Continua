package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store"
)

// putTrace stores a trace that starts at start, with a session, an ingest batch, an event
// and the given number of LLM spans.
func putTrace(t *testing.T, s *Store, project uuid.UUID, id string, start time.Time, spans int) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
		if _, err := tx.ClaimBatch(ctx, project, id, "hash"); err != nil {
			return err
		}
		session, err := tx.UpsertSessionContext(ctx, project, id, store.SessionContextParams{})
		if err != nil {
			return err
		}
		trace, err := tx.UpsertTrace(ctx, &store.UpsertTraceParams{
			ProjectID: project, TraceID: id, Name: &id, SessionID: &session.ID, Status: "completed", StartTime: &start,
		})
		if err != nil {
			return err
		}
		for i := range spans {
			if err := tx.UpsertSpan(ctx, &store.UpsertSpanParams{
				ProjectID: project, TraceID: trace.ID, SpanID: fmt.Sprintf("s%d", i), Name: "answer", Type: "llm",
				Status: "completed", Level: "default", StartTime: start, Input: json.RawMessage(`"refund the order"`),
			}); err != nil {
				return err
			}
		}
		_, err = tx.InsertSpanEvent(ctx, &store.InsertSpanEventParams{
			ProjectID: project, TraceID: trace.ID, SpanID: "s0", EventType: "log", Level: "info",
		})
		return err
	}))
}

// rowCounts returns the number of rows of each table of the file.
func rowCounts(t *testing.T, s *Store) map[string]int {
	t.Helper()
	rows, err := s.read.Query(`SELECT name FROM pragma_table_list
		WHERE schema = 'main' AND type IN ('table', 'virtual') AND name NOT LIKE 'sqlite_%'`)
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	counts := map[string]int{}
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		var n int
		require.NoError(t, s.read.QueryRow("SELECT count(*) FROM "+name).Scan(&n))
		counts[name] = n
	}
	require.NoError(t, rows.Err())
	return counts
}

// One transaction of a project delete deletes a part of a large trace. The project stays
// readable, the transactions come to an end while an ingest writes to the project, and a
// new delete finishes one that stopped, with a row left in no table.
func TestDeleteProjectInBatches(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	start := time.Now().Add(-time.Hour)
	kept, err := s.CreateProject(ctx, "kept")
	require.NoError(t, err)
	putTrace(t, s, kept.ID, "kept", start, 2)
	want := rowCounts(t, s)

	doomed, err := s.CreateProject(ctx, "doomed")
	require.NoError(t, err)
	putTrace(t, s, doomed.ID, "large", start, projectDeleteBatch+1)
	putTrace(t, s, doomed.ID, "small", start.Add(time.Minute), 1)
	require.NoError(t, s.CreateAIThread(ctx, &store.AIThread{
		ID: uuid.New(), ProjectID: doomed.ID, ScopeKind: "project", CreatedAt: start, UpdatedAt: start,
	}))
	_, err = s.IndexPayloads(ctx, doomed.ID, false, func(text string) string { return text }, time.Minute)
	require.NoError(t, err)
	spec := store.VecSpec{Model: "fake/model"}
	require.NoError(t, s.PrepareVecIndex(ctx, doomed.ID, spec, 2))
	vectors, err := s.NextVecBatch(ctx, doomed.ID, spec, 10)
	require.NoError(t, err)
	for i := range vectors.Docs {
		vectors.Docs[i].Vector = []float32{1, 0}
	}
	saved, err := s.SaveVecBatch(ctx, &vectors)
	require.NoError(t, err)
	require.True(t, saved)

	before := time.Now().UnixMicro()
	deleteBatch := func() (done bool) {
		require.NoError(t, s.writeTx(ctx, func(tx *Tx) (err error) {
			done, err = tx.deleteProjectBatch(ctx, doomed.ID, before)
			return err
		}))
		return done
	}
	require.False(t, deleteBatch())
	assert.Equal(t, want["spans"]+2, rowCounts(t, s)["spans"])
	traces, err := s.CountTraces(ctx, store.BoundScope(doomed.ID))
	require.NoError(t, err)
	assert.Equal(t, int64(2), traces)

	late := 0
	for done := false; !done; late++ {
		require.Less(t, late, 5, "the batches must not take the rows that arrive in the meantime")
		putTrace(t, s, doomed.ID, fmt.Sprintf("late%d", late), start.Add(-time.Minute), 1)
		done = deleteBatch()
	}
	traces, err = s.CountTraces(ctx, store.BoundScope(doomed.ID))
	require.NoError(t, err)
	assert.Equal(t, int64(late), traces)

	require.NoError(t, s.DeleteProject(ctx, doomed.ID))
	assert.Equal(t, want, rowCounts(t, s))
	require.ErrorIs(t, s.DeleteProject(ctx, doomed.ID), store.ErrNotFound)
}

// The last step of a project delete runs without foreign keys, so it must not leave a row
// behind, and the write connection must have them again afterwards, also when the delete
// fails or its request is cancelled.
func TestDeleteProjectKeepsForeignKeys(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	foreignKeys := func() (on bool) {
		require.NoError(t, s.write.QueryRow("PRAGMA foreign_keys").Scan(&on))
		return on
	}
	project, err := s.CreateProject(ctx, "p")
	require.NoError(t, err)
	putTrace(t, s, project.ID, "t", time.Now(), 1)

	require.NoError(t, s.withWriteConn(ctx, func(conn *sql.Conn) error {
		empty, err := s.deleteEmptyProject(ctx, conn, project.ID)
		assert.False(t, empty, "the project has a trace")
		return err
	}))
	_, err = s.GetProject(ctx, project.ID)
	require.NoError(t, err)
	assert.True(t, foreignKeys())

	require.NoError(t, s.DeleteProject(ctx, project.ID))
	assert.True(t, foreignKeys())
	require.ErrorIs(t, s.DeleteProject(ctx, project.ID), store.ErrNotFound)
	assert.True(t, foreignKeys())

	for i := range 500 {
		cancelled, cancel := context.WithCancel(ctx)
		time.AfterFunc(time.Duration(i)*time.Microsecond, cancel)
		_ = s.withWriteConn(ctx, func(conn *sql.Conn) error {
			_, err := s.deleteEmptyProject(cancelled, conn, project.ID)
			return err
		})
		cancel()
		require.True(t, foreignKeys(), "cancelled after %d µs", i)
	}
	counts := rowCounts(t, s)
	for _, table := range []string{"projects", "sessions", "traces", "spans", "span_events", "ingest_batches", "fts_meta"} {
		assert.Zero(t, counts[table], table)
	}
}
