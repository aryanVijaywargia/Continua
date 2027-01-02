package sqlite_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// The tests of the vector index of the semantic search (#618).

var testSpec = store.VecSpec{Model: "fake/model", Redacted: true}

// vecWorld is a project whose vector index has two dimensions.
type vecWorld struct {
	store   *sqlite.Store
	db      *sql.DB
	project uuid.UUID
}

func newVecWorld(t *testing.T) *vecWorld {
	t.Helper()
	path := filepath.Join(t.TempDir(), "continua.db")
	s := openStore(t, path)
	w := &vecWorld{store: s, db: openFile(t, path), project: testutil.CreateProject(t, s).ID}
	require.NoError(t, s.PrepareVecIndex(context.Background(), w.project, testSpec, 2))
	return w
}

func (w *vecWorld) trace(t *testing.T, project uuid.UUID, name string) uuid.UUID {
	t.Helper()
	return testutil.UpsertTrace(t, w.store, &store.UpsertTraceParams{ProjectID: project, TraceID: name, Name: &name}).ID
}

func (w *vecWorld) span(t *testing.T, project, trace uuid.UUID, name, kind, status string) {
	t.Helper()
	testutil.UpsertSpan(t, w.store, &store.UpsertSpanParams{
		ProjectID: project, TraceID: trace, SpanID: name, Name: name, Type: kind, Status: status, Level: "default",
		StartTime: t0Time(), Output: json.RawMessage(`"out of ` + name + `"`),
	})
}

// next reads a batch and gives each document a vector that points at angle(name).
func (w *vecWorld) next(t *testing.T, limit int, angle func(name string) []float32) store.VecBatch {
	t.Helper()
	batch, err := w.store.NextVecBatch(context.Background(), w.project, testSpec, limit)
	require.NoError(t, err)
	for i := range batch.Docs {
		doc := &batch.Docs[i]
		doc.Hash, doc.Vector = doc.Name+doc.Message+doc.Output, angle(doc.Name)
	}
	return batch
}

func (w *vecWorld) save(t *testing.T, batch *store.VecBatch) bool {
	t.Helper()
	saved, err := w.store.SaveVecBatch(context.Background(), batch)
	require.NoError(t, err)
	return saved
}

// index embeds everything that is left.
func (w *vecWorld) index(t *testing.T, angle func(name string) []float32) {
	t.Helper()
	for {
		batch := w.next(t, 3, angle)
		require.True(t, w.save(t, &batch))
		if batch.Done {
			return
		}
	}
}

func right(string) []float32 { return []float32{1, 0} }

// hashes returns the content_hash of each document that has a vector, in the order of the
// ids: the last trace first, and the last span last.
func (w *vecWorld) hashes(t *testing.T) []string {
	t.Helper()
	rows, err := w.db.Query("SELECT content_hash FROM span_vec_docs d JOIN span_vec v ON v.doc_id = d.doc_id ORDER BY d.doc_id")
	require.NoError(t, err)
	defer func() { require.NoError(t, rows.Close()) }()
	var got []string
	for rows.Next() {
		var hash string
		require.NoError(t, rows.Scan(&hash))
		got = append(got, hash)
	}
	require.NoError(t, rows.Err())
	return got
}

// quiet moves the last write of every span back by store.VecQuietTime.
func (w *vecWorld) quiet(t *testing.T) {
	t.Helper()
	_, err := w.db.Exec("UPDATE spans SET updated_at = updated_at - ?", store.VecQuietTime.Microseconds())
	require.NoError(t, err)
}

func (w *vecWorld) coverage(t *testing.T) float64 {
	t.Helper()
	index, err := w.store.VecIndex(context.Background(), w.project, testSpec)
	require.NoError(t, err)
	return index.Coverage
}

// Every LLM, tool, agent or failed span and every named trace of the project gets one
// document. A batch that was read and never saved leaves no gap, and one that a second
// reader saved first is dropped.
func TestVecIndexReadsEachDocumentOnce(t *testing.T) {
	t.Parallel()
	w := newVecWorld(t)
	other := testutil.CreateProject(t, w.store).ID
	var want []string
	for i := range 8 {
		name := fmt.Sprintf("t%d", i)
		trace := w.trace(t, w.project, name)
		w.span(t, other, w.trace(t, other, "other-"+name), "other-"+name, "llm", "completed")
		want = append([]string{name}, want...)
		for j, kind := range []string{"llm", "chain", "tool", "agent"} {
			w.span(t, w.project, trace, fmt.Sprintf("%s-%s", name, kind), kind, "completed")
			if j != 1 {
				want = append(want, fmt.Sprintf(`%[1]s-%[2]s"out of %[1]s-%[2]s"`, name, kind))
			}
		}
	}
	assert.Zero(t, w.coverage(t))

	abandoned := w.next(t, 5, right)
	require.Len(t, abandoned.Docs, 5)
	first := w.next(t, 5, right)
	require.Equal(t, abandoned.Docs, first.Docs)
	require.True(t, w.save(t, &first))
	require.False(t, w.save(t, &abandoned), "the index moved after this batch was read")
	assert.InDelta(t, 6.0/40, w.coverage(t), 1e-9, "the batch passed one span without a document")

	w.index(t, right)
	assert.Equal(t, want, w.hashes(t))
	assert.InDelta(t, 1, w.coverage(t), 0)
}

// The newest rows come first, and those that arrive before the index has read the older ones
// come before these. The older ones and the traces get a part of each batch.
func TestVecIndexReadsTheNewestRowsFirst(t *testing.T) {
	t.Parallel()
	w := newVecWorld(t)
	add := func(names ...string) {
		for _, name := range names {
			w.span(t, w.project, w.trace(t, w.project, "t-"+name), name, "llm", "completed")
		}
	}
	read := func() (names []string) {
		batch := w.next(t, 4, right)
		require.True(t, w.save(t, &batch))
		for i := range batch.Docs {
			names = append(names, batch.Docs[i].Name)
		}
		return names
	}
	add("a", "b", "c", "d", "e")
	assert.Equal(t, []string{"t-e", "t-d", "e", "d"}, read())
	assert.InDelta(t, 4.0/10, w.coverage(t), 1e-9)
	add("f")
	assert.Equal(t, []string{"t-f", "t-c", "f", "c"}, read())
	assert.InDelta(t, 8.0/12, w.coverage(t), 1e-9)
	assert.Equal(t, []string{"t-b", "t-a", "b", "a"}, read())
	assert.InDelta(t, 1, w.coverage(t), 0)

	// The next rows are newest first too.
	assert.Empty(t, read())
	add("g", "h", "i")
	assert.Equal(t, []string{"t-i", "t-h", "i", "h"}, read())
	assert.Equal(t, []string{"t-g", "g"}, read())
	assert.InDelta(t, 1, w.coverage(t), 0)
}

// A batch reads a window of rowids, and the rows of a project can be many windows apart.
func TestVecIndexReadsAGapOfManyWindows(t *testing.T) {
	t.Parallel()
	w := newVecWorld(t)
	trace := w.trace(t, w.project, "t")
	for i, name := range []string{"a", "b", "c", "d"} {
		w.span(t, w.project, trace, name, "llm", "completed")
		_, err := w.db.Exec("UPDATE spans SET rowid = ? WHERE span_id = ?", 1+2_500*i, name)
		require.NoError(t, err)
	}
	w.index(t, right)
	assert.Equal(t, []string{"t", `a"out of a"`, `b"out of b"`, `c"out of c"`, `d"out of d"`}, w.hashes(t))
	assert.InDelta(t, 1, w.coverage(t), 0)
}

// A span that runs waits until it ends, however often it changes. When its producer
// crashed, the index embeds it as it is once nothing wrote to it for a time.
func TestVecIndexWaitsForARunningSpan(t *testing.T) {
	t.Parallel()
	w := newVecWorld(t)
	trace := w.trace(t, w.project, "t")
	write := func(name, status, output string) {
		testutil.UpsertSpan(t, w.store, &store.UpsertSpanParams{
			ProjectID: w.project, TraceID: trace, SpanID: name, Name: name, Type: "llm", Status: status, Level: "default",
			StartTime: t0Time(), Output: json.RawMessage(output),
		})
	}
	write("ends", "running", `"1"`)
	write("crashed", "running", `"1"`)
	w.index(t, right)
	write("ends", "running", `"2"`)
	write("crashed", "running", `"2"`)
	w.index(t, right)
	assert.Equal(t, []string{"t"}, w.hashes(t))
	assert.InDelta(t, 1.0/3, w.coverage(t), 1e-9, "a search does not find the two spans")
	index, err := w.store.VecIndex(context.Background(), w.project, testSpec)
	require.NoError(t, err)
	assert.Equal(t, int64(1), index.Docs, "the documents are those that the index has read")

	write("ends", "completed", `"3"`)
	w.index(t, right)
	assert.Equal(t, []string{"t", `ends"3"`}, w.hashes(t))

	w.quiet(t)
	w.index(t, right)
	assert.Equal(t, []string{"t", `ends"3"`, `crashed"2"`}, w.hashes(t))
	assert.InDelta(t, 1, w.coverage(t), 0)

	write("crashed", "running", `"4"`)
	w.index(t, right)
	assert.Equal(t, []string{"t", `ends"3"`, `crashed"2"`}, w.hashes(t), "the producer lives, so the span waits again")
	write("crashed", "failed", `"5"`)
	w.index(t, right)
	assert.Equal(t, []string{"t", `ends"3"`, `crashed"5"`}, w.hashes(t))
}

// A producer can send the end of a span and no status, which ingest stores as running.
func TestVecIndexReadsASpanWithAnEndTime(t *testing.T) {
	t.Parallel()
	w := newVecWorld(t)
	trace := w.trace(t, w.project, "t")
	write := func(name string, end *time.Time) {
		testutil.UpsertSpan(t, w.store, &store.UpsertSpanParams{
			ProjectID: w.project, TraceID: trace, SpanID: name, Name: name, Type: "llm", Status: "running", Level: "default",
			StartTime: t0Time(), EndTime: end,
		})
	}
	write("ended", testutil.Ptr(t0Time().Add(time.Second)))
	write("ends", nil)
	w.index(t, right)
	assert.Equal(t, []string{"t", "ended"}, w.hashes(t))
	write("ends", testutil.Ptr(t0Time().Add(time.Second)))
	w.index(t, right)
	assert.Equal(t, []string{"t", "ended", "ends"}, w.hashes(t))
	assert.InDelta(t, 1, w.coverage(t), 0)
}

// A document follows its row: a changed span is read again, a span that fails gets a
// document, and so does its trace's first error.
func TestVecIndexFollowsWrites(t *testing.T) {
	t.Parallel()
	w := newVecWorld(t)
	trace := w.trace(t, w.project, "t1")
	w.span(t, w.project, trace, "ask", "llm", "completed")
	w.span(t, w.project, trace, "step", "chain", "running")
	w.index(t, right)
	assert.Equal(t, []string{"t1", `ask"out of ask"`}, w.hashes(t))

	w.span(t, w.project, trace, "ask", "llm", "completed") // Nothing changes.
	batch := w.next(t, 10, right)
	assert.Empty(t, batch.Docs)
	require.True(t, batch.Done)

	testutil.UpsertSpan(t, w.store, &store.UpsertSpanParams{
		ProjectID: w.project, TraceID: trace, SpanID: "step", Name: "step", Type: "chain", Status: "failed", Level: "default",
		StatusMessage: testutil.Ptr("card declined"), StartTime: t0Time(),
	})
	testutil.UpsertSpan(t, w.store, &store.UpsertSpanParams{
		ProjectID: w.project, TraceID: trace, SpanID: "ask", Name: "ask", Type: "llm", Status: "completed", Level: "default",
		StartTime: t0Time(), Output: json.RawMessage(`"refund"`),
	})
	assert.Less(t, w.coverage(t), 1.0)
	w.index(t, right)
	assert.Equal(t, []string{"t1card declined", `ask"refund"`, `stepcard declined"out of step"`}, w.hashes(t))
}

// A row that changes while its batch is out is read again.
func TestVecIndexReadsARowAgainThatChangedInABatch(t *testing.T) {
	t.Parallel()
	w := newVecWorld(t)
	trace := w.trace(t, w.project, "t1")
	testutil.UpsertTrace(t, w.store, &store.UpsertTraceParams{ProjectID: w.project, TraceID: "unnamed"})
	w.span(t, w.project, trace, "ask", "llm", "completed")
	w.span(t, w.project, trace, "step", "chain", "running")

	batch := w.next(t, 10, right)
	require.Len(t, batch.Docs, 2)
	testutil.UpsertSpan(t, w.store, &store.UpsertSpanParams{
		ProjectID: w.project, TraceID: trace, SpanID: "ask", Name: "ask", Type: "llm", Status: "completed", Level: "default",
		StartTime: t0Time(), Output: json.RawMessage(`"refund"`),
	})
	w.span(t, w.project, trace, "step", "chain", "failed")
	testutil.UpsertTrace(t, w.store, &store.UpsertTraceParams{ProjectID: w.project, TraceID: "unnamed", Name: testutil.Ptr("named")})
	require.True(t, w.save(t, &batch))

	w.index(t, right)
	assert.Equal(t, []string{"named", "t1", `ask"refund"`, `step"out of step"`}, w.hashes(t))
}

// A row that changed before the index read it is in a batch once.
func TestVecIndexReadsAChangedNewRowOnce(t *testing.T) {
	t.Parallel()
	w := newVecWorld(t)
	trace := w.trace(t, w.project, "t1")
	w.span(t, w.project, trace, "ask", "llm", "running")
	w.span(t, w.project, trace, "ask", "llm", "completed")
	testutil.UpsertTrace(t, w.store, &store.UpsertTraceParams{ProjectID: w.project, TraceID: "t1", Name: testutil.Ptr("renamed")})

	batch := w.next(t, 10, right)
	assert.Len(t, batch.Docs, 2)
	assert.True(t, batch.Done)
	require.True(t, w.save(t, &batch))
	assert.Equal(t, []string{"renamed", `ask"out of ask"`}, w.hashes(t))
	assert.InDelta(t, 1, w.coverage(t), 0)
}

// The document of a trace follows its first error, also when the message of a failed span
// comes after the failure, when another failed span becomes the first one, and before the
// index read the trace.
func TestVecIndexFollowsTheFirstError(t *testing.T) {
	t.Parallel()
	w := newVecWorld(t)
	trace := w.trace(t, w.project, "t1")
	fail := func(name string, start time.Time, message *string) {
		testutil.UpsertSpan(t, w.store, &store.UpsertSpanParams{
			ProjectID: w.project, TraceID: trace, SpanID: name, Name: name, Type: "chain", Status: "failed", Level: "default",
			StatusMessage: message, StartTime: start,
		})
	}
	fail("a", t0Time(), nil)
	batch := w.next(t, 10, right)
	fail("a", t0Time(), testutil.Ptr("late"))
	require.True(t, w.save(t, &batch))
	w.index(t, right)
	assert.Equal(t, []string{"t1late", "alate"}, w.hashes(t))

	fail("b", t0Time().Add(time.Second), testutil.Ptr("second"))
	w.index(t, right)
	assert.Equal(t, []string{"t1late", "alate", "bsecond"}, w.hashes(t))
	fail("b", t0Time().Add(-time.Second), testutil.Ptr("second"))
	w.index(t, right)
	assert.Equal(t, []string{"t1second", "alate", "bsecond"}, w.hashes(t))
}

// A document that the model refuses has no vector, also when an earlier text had one. The
// index counts it and goes on. A trace without any text gets no document.
func TestVecIndexSkipsADocument(t *testing.T) {
	t.Parallel()
	w := newVecWorld(t)
	trace := w.trace(t, w.project, "t1")
	w.trace(t, w.project, "")
	w.span(t, w.project, trace, "ask", "llm", "completed")
	w.index(t, right)
	assert.Equal(t, []string{"t1", `ask"out of ask"`}, w.hashes(t))

	w.span(t, w.project, trace, "ask", "llm", "failed")
	testutil.UpsertTrace(t, w.store, &store.UpsertTraceParams{ProjectID: w.project, TraceID: "t1", Name: testutil.Ptr("renamed")})
	batch := w.next(t, 10, right)
	require.Len(t, batch.Docs, 2)
	span := &batch.Docs[slices.IndexFunc(batch.Docs, func(doc store.VecDoc) bool { return doc.ID > 0 })]
	span.Vector, span.Skipped = nil, true
	require.True(t, w.save(t, &batch))
	assert.Equal(t, []string{"renamed"}, w.hashes(t))
	index, err := w.store.VecIndex(context.Background(), w.project, testSpec)
	require.NoError(t, err)
	assert.Equal(t, store.VecIndex{Docs: 2, Skipped: 1, Coverage: 1, Stored: true}, index)
}

// The vectors of earlier settings count as stored until a delete, which leaves an index that
// another search started in the meantime alone.
func TestDeleteVecIndexKeepsANewIndex(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newVecWorld(t)
	w.trace(t, w.project, "t1")
	w.index(t, right)
	index, err := w.store.VecIndex(ctx, w.project, store.VecSpec{Model: "fake/other"})
	require.NoError(t, err)
	assert.True(t, index.Stored)
	assert.Zero(t, index.Docs)

	deleted, err := platformsqlite.New(w.db).DeleteSomeVecDocs(ctx, platformsqlite.DeleteSomeVecDocsParams{ProjectID: w.project, LimitCount: 10})
	require.NoError(t, err)
	assert.Zero(t, deleted, "the project has an index, so these documents are not the rest of a deleted one")

	require.NoError(t, w.store.DeleteVecIndex(ctx, w.project))
	assert.Empty(t, w.hashes(t))
	index, err = w.store.VecIndex(ctx, w.project, testSpec)
	require.NoError(t, err)
	assert.False(t, index.Stored)
}

// After random writes between the steps of the index, it has the same documents as an index
// that starts after them.
func TestVecIndexMatchesARebuildAfterRandomWrites(t *testing.T) {
	t.Parallel()
	w := newVecWorld(t)
	random := rand.New(rand.NewPCG(1, 2))
	pick := func(values ...string) string { return values[random.IntN(len(values))] }
	for round := range 80 {
		for range 4 {
			id := pick("t1", "t2", "t3")
			trace := store.UpsertTraceParams{ProjectID: w.project, TraceID: id}
			if random.IntN(4) == 0 {
				trace.Name = testutil.Ptr(pick("", "a", "b"))
			}
			span := store.UpsertSpanParams{
				ProjectID: w.project, TraceID: testutil.UpsertTrace(t, w.store, &trace).ID, SpanID: fmt.Sprint(random.IntN(40)),
				Name: pick("n", "m"), Level: "default", Type: pick("llm", "chain"), Status: pick("running", "completed", "failed"),
				StartTime: t0Time().Add(-time.Duration(random.IntN(100*(round+1))) * time.Second), Output: json.RawMessage(pick(`"1"`, `"2"`)),
			}
			if random.IntN(3) == 0 {
				span.StatusMessage = testutil.Ptr(fmt.Sprint("error ", random.IntN(50)))
			}
			testutil.UpsertSpan(t, w.store, &span)
			if random.IntN(4) == 0 {
				w.quiet(t)
			}
			batch := w.next(t, 3, right)
			if random.IntN(2) == 0 {
				w.save(t, &batch)
			}
		}
		w.quiet(t)
		w.index(t, right)
		assert.InDelta(t, 1, w.coverage(t), 0)
		got := w.hashes(t)
		require.NoError(t, w.store.DeleteVecIndex(context.Background(), w.project))
		require.NoError(t, w.store.PrepareVecIndex(context.Background(), w.project, testSpec, 2))
		w.index(t, right)
		require.Equal(t, w.hashes(t), got, "round %d", round)
	}
}

// A project delete takes its vectors with it. New rows then take the rowids of the deleted
// ones, and the index of another project does not miss them.
func TestVecIndexAfterADelete(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newVecWorld(t)
	w.span(t, w.project, w.trace(t, w.project, "t1"), "a", "llm", "completed")
	other := testutil.CreateProject(t, w.store).ID
	require.NoError(t, w.store.PrepareVecIndex(ctx, other, testSpec, 2))
	for _, name := range []string{"x", "y", "z"} {
		w.span(t, other, w.trace(t, other, name), name, "llm", "completed")
	}
	w.index(t, right)
	mine := w.project
	w.project = other
	w.index(t, right)
	require.Len(t, w.hashes(t), 8)
	w.project = mine
	stale := w.next(t, 10, right)

	require.NoError(t, w.store.DeleteProject(ctx, other))
	assert.Equal(t, []string{"t1", `a"out of a"`}, w.hashes(t))
	w.span(t, w.project, w.trace(t, w.project, "t2"), "b", "llm", "completed")
	assert.False(t, w.save(t, &stale), "the rowids of this batch can name other rows now")
	w.index(t, right)
	assert.Equal(t, []string{"t2", "t1", `a"out of a"`, `b"out of b"`}, w.hashes(t))

	require.NoError(t, w.store.DeleteVecIndex(ctx, w.project))
	assert.Empty(t, w.hashes(t))
	_, err := w.store.NextVecBatch(ctx, w.project, testSpec, 10)
	require.ErrorIs(t, err, store.ErrNotFound)
}

// A delete at the end of the tables in the middle of a catch-up moves the end of the gap back
// too, so the index reads the rows that take the freed rowids. A deleted row that the index
// had read counts no longer.
func TestVecIndexAfterADeleteInAGap(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newVecWorld(t)
	add := func(project uuid.UUID, names ...string) {
		for _, name := range names {
			w.span(t, project, w.trace(t, project, "t-"+name), name, "llm", "completed")
		}
	}
	add(w.project, "a", "b", "c")
	other := testutil.CreateProject(t, w.store).ID
	add(other, "x", "y", "z")
	batch := w.next(t, 2, right)
	require.True(t, w.save(t, &batch))
	require.Equal(t, []string{"t-c", `c"out of c"`}, w.hashes(t))

	require.NoError(t, w.store.DeleteProject(ctx, other))
	add(w.project, "d")
	assert.InDelta(t, 2.0/8, w.coverage(t), 1e-9)
	w.index(t, right)
	assert.Equal(t, []string{"t-d", "t-c", "t-b", "t-a", `a"out of a"`, `b"out of b"`, `c"out of c"`, `d"out of d"`}, w.hashes(t))
	assert.InDelta(t, 1, w.coverage(t), 0)

	_, err := w.db.Exec("DELETE FROM traces WHERE trace_id IN ('t-a', 't-b')")
	require.NoError(t, err)
	add(w.project, "e")
	assert.InDelta(t, 4.0/6, w.coverage(t), 1e-9)
}

// A row that is deleted while the model reads its batch does not count as read: the index
// drops the batch and reads the rows that are left.
func TestVecIndexDropsABatchWithADeletedRow(t *testing.T) {
	t.Parallel()
	for name, remove := range map[string]string{
		"span":  "DELETE FROM spans WHERE span_id = 'c'",
		"trace": "DELETE FROM traces WHERE trace_id = 't-c'",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newVecWorld(t)
			for _, name := range []string{"a", "b", "c", "d"} {
				w.span(t, w.project, w.trace(t, w.project, "t-"+name), name, "llm", "completed")
			}
			batch := w.next(t, 4, right)
			_, err := w.db.Exec(remove)
			require.NoError(t, err)
			_, err = w.db.Exec("UPDATE traces SET total_spans = (SELECT COUNT(*) FROM spans s WHERE s.trace_id = traces.id)")
			require.NoError(t, err)
			assert.False(t, w.save(t, &batch))
			assert.Zero(t, w.coverage(t))

			var rows, read int64
			w.index(t, right)
			require.NoError(t, w.db.QueryRow(`SELECT (SELECT COUNT(*) FROM spans) + (SELECT COUNT(*) FROM traces), rows_read
				FROM span_vec_state`).Scan(&rows, &read))
			assert.Equal(t, rows, read)
			assert.InDelta(t, 1, w.coverage(t), 0)
		})
	}
}

// Calls at the same time make one index of a spec, and none deletes what another one made.
// Calls with different specs do not fail.
func TestPrepareVecIndexAtTheSameTime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newVecWorld(t)
	other := store.VecSpec{Model: "fake/other"}
	prepare := func(specs ...store.VecSpec) (generations []int64) {
		const calls = 10
		errs, found := make(chan error, calls), make([]int64, calls)
		for i := range calls {
			go func() {
				err := w.store.PrepareVecIndex(ctx, w.project, specs[i%len(specs)], 2)
				if err == nil {
					err = w.db.QueryRow("SELECT COALESCE(MAX(generation), 0) FROM span_vec_state").Scan(&found[i])
				}
				errs <- err
			}()
		}
		for range calls {
			require.NoError(t, <-errs)
		}
		slices.Sort(found)
		return slices.Compact(found)
	}
	for range 20 {
		require.NoError(t, w.store.DeleteVecIndex(ctx, w.project))
		assert.Len(t, prepare(testSpec), 1)
		prepare(testSpec, other)
	}
}

// Another model, dimension or redaction starts the index again.
func TestPrepareVecIndexStartsAgainForANewSpec(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newVecWorld(t)
	w.trace(t, w.project, "t1")
	for _, next := range []struct {
		spec store.VecSpec
		dim  int
	}{
		{store.VecSpec{Model: "fake/other", Redacted: true}, 2},
		{testSpec, 2},
		{testSpec, 3},
		{testSpec, 2},
		{store.VecSpec{Model: "fake/model"}, 2},
		{testSpec, 2},
	} {
		require.NoError(t, w.store.PrepareVecIndex(ctx, w.project, next.spec, next.dim))
		assert.Empty(t, w.hashes(t), next)
		if next.spec == testSpec && next.dim == 2 {
			w.index(t, right)
			require.NoError(t, w.store.PrepareVecIndex(ctx, w.project, next.spec, next.dim))
			assert.Len(t, w.hashes(t), 1, "the same spec keeps the index")
		}
	}
	require.ErrorIs(t, w.store.PrepareVecIndex(ctx, uuid.New(), testSpec, 2), store.ErrNotFound)
}

// A search ranks every document that passes the filters, so a filter that only the farthest
// one passes finds it. A trace ranks by the nearest of its documents.
func TestNearestSearch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newVecWorld(t)
	angles := map[string][]float32{"t-near": {0, 1}, "t-far": {-1, 0}, "t-mid": {0, 1}, "near": {1, 0}, "far": {-1, 0.1}, "mid": {1, 1}}
	for _, name := range []string{"mid", "far", "near"} {
		w.span(t, w.project, w.trace(t, w.project, "t-"+name), name, "llm", "completed")
	}
	w.trace(t, w.project, "t-late")
	w.index(t, func(name string) []float32 {
		if vector, ok := angles[name]; ok {
			return vector
		}
		return []float32{-1, -1}
	})
	other := testutil.CreateProject(t, w.store).ID
	w.span(t, other, w.trace(t, other, "t-other"), "other", "llm", "completed")

	spans := func(filters ...store.Filter) []string {
		found, err := w.store.SearchSpans(ctx, store.SpanSearch{
			Scope: store.BoundScope(w.project), Near: []float32{2, 0}, Filters: filters, Limit: 10,
		})
		require.NoError(t, err)
		names := make([]string, len(found))
		for i := range found {
			names[i] = found[i].Name
		}
		return names
	}
	assert.Equal(t, []string{"near", "mid", "far"}, spans())
	assert.Equal(t, []string{"far"}, spans(store.Filter{Field: store.FieldName, Op: store.OpContains, Value: "fa"}))
	assert.Equal(t, []string{"mid"}, spans(store.Filter{Field: "trace_name", Op: store.OpEq, Value: "t-mid"}))

	traces := func(limit, offset int32, filters ...store.Filter) ([]string, int64) {
		found, err := w.store.ListTracesFiltered(ctx, store.TraceFilter{
			Scope: store.BoundScope(w.project), Near: []float32{2, 0}, Filters: filters, Limit: limit, Offset: offset,
		})
		require.NoError(t, err)
		names := make([]string, len(found.Traces))
		for i := range found.Traces {
			names[i] = *found.Traces[i].Name
		}
		return names, found.Total
	}
	names, total := traces(2, 0)
	assert.Equal(t, []string{"t-near", "t-mid"}, names)
	assert.Equal(t, int64(4), total)
	names, _ = traces(2, 2)
	assert.Equal(t, []string{"t-late", "t-far"}, names)
	names, total = traces(10, 0, store.Filter{Field: store.FieldKind, Op: store.OpEq, Value: "llm"},
		store.Filter{Field: store.FieldName, Op: store.OpEq, Value: "t-far"})
	assert.Equal(t, []string{"t-far"}, names)
	assert.Equal(t, int64(1), total)
}

// The estimate of a first index comes from the spans of the newest traces.
func TestVecIndexEstimate(t *testing.T) {
	t.Parallel()
	w := newVecWorld(t)
	trace := w.trace(t, w.project, "t1")
	w.span(t, w.project, trace, "abcd", "llm", "completed") // 4 bytes and "out of abcd" in quotes
	w.span(t, w.project, trace, "skip", "chain", "completed")
	index, err := w.store.VecIndex(context.Background(), w.project, testSpec)
	require.NoError(t, err)
	assert.Equal(t, store.VecIndex{RemainingDocs: 2, RemainingBytes: 26, Stored: true}, index)
}
