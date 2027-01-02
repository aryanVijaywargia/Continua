package sqlite_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	rules "github.com/aryanvijaywargia/continua/internal/ai/redact"
	"github.com/aryanvijaywargia/continua/internal/ingest"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// The tests of the index of payload text (#624).

// payloadWorld is a project with a trace, on a file that the test also reads with SQL.
type payloadWorld struct {
	store   *sqlite.Store
	db      *sql.DB
	path    string
	project uuid.UUID
	trace   uuid.UUID
}

func newPayloadWorld(t *testing.T) *payloadWorld {
	t.Helper()
	path := filepath.Join(t.TempDir(), "continua.db")
	s := openStore(t, path)
	w := &payloadWorld{store: s, db: openFile(t, path), path: path, project: testutil.CreateProject(t, s).ID}
	w.trace = w.traceOf(t, w.project, "t1")
	return w
}

func (w *payloadWorld) traceOf(t *testing.T, project uuid.UUID, name string) uuid.UUID {
	t.Helper()
	return testutil.UpsertTrace(t, w.store, &store.UpsertTraceParams{ProjectID: project, TraceID: name, Name: &name}).ID
}

func (w *payloadWorld) span(t *testing.T, project, trace uuid.UUID, id, input, output string) {
	t.Helper()
	params := &store.UpsertSpanParams{
		ProjectID: project, TraceID: trace, SpanID: id, Name: "step " + id, Type: "llm", Status: "completed",
		Level: "default", StartTime: t0Time(),
	}
	if input != "" {
		params.Input = json.RawMessage(input)
	}
	if output != "" {
		params.Output = json.RawMessage(output)
	}
	testutil.UpsertSpan(t, w.store, params)
}

func (w *payloadWorld) index(t *testing.T, redacted bool, clean func(string) string) float64 {
	t.Helper()
	coverage, err := w.store.IndexPayloads(context.Background(), w.project, redacted, clean, time.Minute)
	require.NoError(t, err)
	return coverage
}

// coverage returns the coverage of the unredacted index, through a store that is open
// read-only and so indexes nothing.
func (w *payloadWorld) coverage(t *testing.T) float64 {
	t.Helper()
	readOnly, err := sqlite.OpenReadOnly(context.Background(), w.path)
	require.NoError(t, err)
	defer func() { require.NoError(t, readOnly.Close()) }()
	coverage, err := readOnly.IndexPayloads(context.Background(), w.project, false, nil, time.Minute)
	require.NoError(t, err)
	return coverage
}

// find returns the span ids that a search of the payload text finds, best first.
func (w *payloadWorld) find(t *testing.T, project uuid.UUID, query string, redacted bool) []string {
	t.Helper()
	matches, err := w.store.SearchSpans(context.Background(), store.SpanSearch{
		Scope: store.BoundScope(project), Query: query, Limit: 50, InPayloads: true, PayloadsRedacted: redacted,
	})
	require.NoError(t, err)
	ids := make([]string, len(matches))
	for i := range matches {
		ids[i] = matches[i].SpanID
		assert.Nil(t, matches[i].Snippet)
	}
	return ids
}

func (w *payloadWorld) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, w.db.QueryRow(query, args...).Scan(&n))
	return n
}

// indexed counts the rows of fts_payload that have the word.
func (w *payloadWorld) indexed(t *testing.T, word string) int {
	t.Helper()
	return w.count(t, "SELECT count(*) FROM fts_payload WHERE fts_payload MATCH ?", word)
}

// A project that never searches payload text has no index, and its writes add nothing.
func TestPayloadIndexStartsWithTheFirstSearch(t *testing.T) {
	w := newPayloadWorld(t)
	w.span(t, w.project, w.trace, "s1", `{"prompt":"refund the order"}`, `"declined by the bank"`)
	w.span(t, w.project, w.trace, "s1", ``, `"approved later"`)
	assert.Zero(t, w.count(t, "SELECT count(*) FROM fts_payload_docs"))
	assert.Zero(t, w.count(t, "SELECT count(*) FROM fts_payload_state"))
	assert.Empty(t, w.find(t, w.project, "refund", false))

	other := testutil.CreateProject(t, w.store).ID
	w.span(t, other, w.traceOf(t, other, "t2"), "o1", `"refund elsewhere"`, ``)
	w.span(t, w.project, w.trace, "s2", ``, ``)

	assert.Equal(t, 1.0, w.index(t, false, nil))
	assert.Equal(t, []string{"s1"}, w.find(t, w.project, "refund", false))
	assert.Equal(t, []string{"s1"}, w.find(t, w.project, "approved", false), "the output counts")
	assert.Empty(t, w.find(t, w.project, "declined", false), "the old output is gone")
	assert.Empty(t, w.find(t, w.project, "refund", true), "the index has the other form")
	assert.Empty(t, w.find(t, other, "refund", false), "the other project has no index")
	assert.Equal(t, 1, w.count(t, "SELECT count(*) FROM fts_payload_docs"), "a span without text has no document")
}

// The spans with more of the words come first, and the filters hold.
func TestPayloadSearchRanks(t *testing.T) {
	w := newPayloadWorld(t)
	w.span(t, w.project, w.trace, "once", `"timeout in a long text of many other words that dilute it"`, ``)
	w.span(t, w.project, w.trace, "often", `"timeout timeout"`, `"timeout"`)
	require.Equal(t, 1.0, w.index(t, false, nil))
	assert.Equal(t, []string{"often", "once"}, w.find(t, w.project, "timeout", false))
	assert.Equal(t, []string{"once"}, w.find(t, w.project, "dilute,other-words", false), "punctuation splits words")
	assert.Empty(t, w.find(t, w.project, ".,;", false))

	matches, err := w.store.SearchSpans(context.Background(), store.SpanSearch{
		Scope: store.BoundScope(w.project), Query: "timeout", Limit: 50, InPayloads: true,
		Filters: []store.Filter{{Field: store.FieldName, Op: store.OpEq, Value: "step once"}},
	})
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Equal(t, "once", matches[0].SpanID)
}

// A change of a payload after the index read it makes the span unread, and the next call
// reads it again. A span without text gets a document when it gets text.
func TestPayloadIndexFollowsChanges(t *testing.T) {
	w := newPayloadWorld(t)
	w.span(t, w.project, w.trace, "s1", `"first words"`, ``)
	w.span(t, w.project, w.trace, "s2", ``, ``)
	require.Equal(t, 1.0, w.index(t, false, nil))

	w.span(t, w.project, w.trace, "s1", `"second words"`, ``)
	w.span(t, w.project, w.trace, "s2", ``, `"late output"`)
	assert.Zero(t, w.indexed(t, "first"), "the old text goes at once")
	assert.Empty(t, w.find(t, w.project, "second", false))
	assert.Zero(t, w.coverage(t), "two spans of two changed")

	assert.Equal(t, 1.0, w.index(t, false, nil))
	assert.Equal(t, []string{"s1"}, w.find(t, w.project, "second", false))
	assert.Equal(t, []string{"s2"}, w.find(t, w.project, "late", false))
}

// The spans of a deleted trace or project leave no text in the index.
func TestPayloadIndexForgetsDeletedSpans(t *testing.T) {
	w := newPayloadWorld(t)
	w.span(t, w.project, w.trace, "s1", `"alpha"`, ``)
	other := w.traceOf(t, w.project, "t2")
	w.span(t, w.project, other, "s2", `"beta"`, ``)
	w.span(t, w.project, other, "s3", `"gamma"`, ``)
	require.Equal(t, 1.0, w.index(t, false, nil))

	_, err := w.db.Exec("DELETE FROM traces WHERE id = ?", other)
	require.NoError(t, err)
	assert.Zero(t, w.indexed(t, "beta"))
	assert.Zero(t, w.indexed(t, "gamma"))
	assert.Equal(t, 1, w.count(t, "SELECT count(*) FROM fts_payload_docs"))
	assert.Equal(t, 1.0, w.coverage(t))

	w.span(t, w.project, w.trace, "s4", `"delta"`, ``)
	assert.Equal(t, 0.5, w.coverage(t))
	assert.Equal(t, 1.0, w.index(t, false, nil), "a new span with a rowid that the index read is read")
	assert.Equal(t, []string{"s4"}, w.find(t, w.project, "delta", false))
	require.NoError(t, w.store.DeleteProject(context.Background(), w.project))
	assert.Zero(t, w.indexed(t, "alpha"))
	assert.Zero(t, w.indexed(t, "delta"))
	assert.Zero(t, w.count(t, "SELECT count(*) FROM fts_payload_docs"))
}

// redact is a fake redaction: the word "secret" and the next one become a placeholder.
func redact(text string) string {
	fields := strings.Fields(text)
	for i := 0; i < len(fields)-1; i++ {
		if strings.Contains(fields[i], "secret") {
			fields[i+1] = "[SECRET_1]"
		}
	}
	return strings.Join(fields, " ")
}

// A redacted index holds no hidden value. A change of the form starts the index again.
func TestPayloadIndexOfRedactedText(t *testing.T) {
	w := newPayloadWorld(t)
	w.span(t, w.project, w.trace, "s1", `"the secret hunter2 is here"`, ``)
	require.Equal(t, 1.0, w.index(t, true, redact))
	assert.Empty(t, w.find(t, w.project, "hunter2", true))
	assert.Equal(t, []string{"s1"}, w.find(t, w.project, "here", true))
	assert.Zero(t, w.indexed(t, "hunter2"))

	require.Equal(t, 1.0, w.index(t, false, nil))
	assert.Equal(t, []string{"s1"}, w.find(t, w.project, "hunter2", false))
	assert.Empty(t, w.find(t, w.project, "here", true), "the redacted index is gone")
	assert.Equal(t, 1, w.count(t, "SELECT count(*) FROM fts_payload_docs"))
}

// An index that older rules redacted can hold a secret that they did not find.
func TestPayloadIndexOfOlderRulesIsMadeAgain(t *testing.T) {
	w := newPayloadWorld(t)
	w.span(t, w.project, w.trace, "s1", `"run hunter2"`, "")
	w.index(t, true, func(text string) string { return text }) // the older rules
	_, err := w.db.Exec("UPDATE fts_payload_state SET redacted = 1")
	require.NoError(t, err)
	assert.Empty(t, w.find(t, w.project, "hunter2", true))

	assert.InDelta(t, 1, w.index(t, true, func(text string) string { return strings.ReplaceAll(text, "hunter2", "") }), 0)
	assert.Empty(t, w.find(t, w.project, "hunter2", true))
	assert.Equal(t, []string{"s1"}, w.find(t, w.project, "run", true))
}

// A document that the delete of an index of the other form left behind is not found: the
// new index has not read its span.
func TestPayloadIndexHidesDocumentsPastItsCursor(t *testing.T) {
	w := newPayloadWorld(t)
	w.span(t, w.project, w.trace, "s1", `"the secret hunter2"`, ``)
	require.Equal(t, 1.0, w.index(t, false, nil))
	_, err := w.db.Exec("UPDATE fts_payload_state SET redacted = ?, spans_through = 0, rows_read = 0", rules.Version)
	require.NoError(t, err)
	assert.Empty(t, w.find(t, w.project, "hunter2", true))
	require.Equal(t, 1.0, w.index(t, true, redact))
	assert.Empty(t, w.find(t, w.project, "hunter2", true))
}

// A batch reads payloadBatch rowids, so a budget can end the index half way. Each batch
// commits, and the next call goes on from it.
func TestPayloadIndexGoesOnFromTheLastBatch(t *testing.T) {
	w := newPayloadWorld(t)
	for i := range 1200 {
		w.span(t, w.project, w.trace, fmt.Sprintf("s%d", i), fmt.Sprintf(`"word%d common"`, i), ``)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := w.store.IndexPayloads(ctx, w.project, false, nil, time.Minute)
	require.Error(t, err)

	coverage, err := w.store.IndexPayloads(context.Background(), w.project, false, nil, time.Nanosecond)
	require.NoError(t, err)
	assert.InDelta(t, 200.0/1200, coverage, 0.01, "one batch")
	assert.Len(t, w.find(t, w.project, "common", false), 50)
	assert.Equal(t, 1.0, w.index(t, false, nil))
	assert.Equal(t, []string{"s1199"}, w.find(t, w.project, "word1199", false))
}

// A store that is open read-only writes nothing, and gives the coverage of the index that
// is there.
func TestPayloadIndexOfAReadOnlyStore(t *testing.T) {
	w := newPayloadWorld(t)
	w.span(t, w.project, w.trace, "s1", `"alpha"`, ``)
	assert.Zero(t, w.coverage(t))
	assert.Zero(t, w.count(t, "SELECT count(*) FROM fts_payload_state"))
	require.Equal(t, 1.0, w.index(t, false, nil))
	assert.Equal(t, 1.0, w.coverage(t))
}

// The index holds the words of a stored JSON document, not its escapes: a word after "\n"
// or "<" is a word of its own.
func TestPayloadIndexReadsTheWordsOfJSON(t *testing.T) {
	w := newPayloadWorld(t)
	now := time.Now()
	req := &ingest.IngestRequest{BatchKey: "b1", Traces: []ingest.TraceInput{{TraceID: "tx", StartTime: &now}}}
	req.Spans = append(req.Spans, ingest.SpanInput{
		TraceID: "tx", SpanID: "esc", Name: "llm", StartTime: now,
		Input:  map[string]any{"content": "first line\nSecond line\tTabbed <b>bold</b> & ampersand \"quoted\" café"},
		Output: "plain\r\nCarriage",
	})
	require.NoError(t, ingestBatch(context.Background(), w.store, w.project, req))
	require.Equal(t, 1.0, w.index(t, false, nil))
	for _, word := range []string{"content", "second", "tabbed", "bold", "ampersand", "quoted", "cafe", "carriage"} {
		assert.Equal(t, []string{"esc"}, w.find(t, w.project, word, false), word)
	}
	for _, word := range []string{"nsecond", "ttabbed", "u003cb"} {
		assert.Empty(t, w.find(t, w.project, word, false), word)
	}

	cut := `"a cut document, \"quoted\"\nnext\u00e9t\u00e9 \ud83d\ude00 \ud83dlone end\`
	assert.Equal(t, `"a cut document,  quoted  next`+"été 😀  lone end\\", store.PayloadText(nil, &cut))
}

// The search splits a query where the tokenizer splits the indexed text, so no character
// of a query makes FTS5 refuse it.
func TestPayloadSearchSplitsQueriesAsTheIndex(t *testing.T) {
	w := newPayloadWorld(t)
	w.span(t, w.project, w.trace, "s1", `"alpha beta"`, ``)
	require.Equal(t, 1.0, w.index(t, false, nil))
	for _, query := range []string{"alpha\u200bbeta", "alpha\u00adbeta", "alpha\x01beta", "alpha\u2060beta", "alpha\ufeffbeta", "alpha*", "^alpha"} {
		assert.Equal(t, []string{"s1"}, w.find(t, w.project, query, false), "%+q", query)
	}
	for _, query := range []string{"e\u0301", "\u0301", "!!!", "NEAR", "alpha OR gamma"} {
		assert.Empty(t, w.find(t, w.project, query, false), "%+q", query)
	}
}

// A batch reads about payloadBatchBytes of payload at most, so long payloads make shorter
// batches.
func TestPayloadIndexBatchesByBytes(t *testing.T) {
	w := newPayloadWorld(t)
	for i := range 5 {
		w.span(t, w.project, w.trace, fmt.Sprintf("s%d", i), `"`+strings.Repeat("long ", 80_000)+`"`, ``)
	}
	coverage, err := w.store.IndexPayloads(context.Background(), w.project, false, nil, time.Nanosecond)
	require.NoError(t, err)
	assert.Equal(t, 0.6, coverage, "three spans of 400 KB")
	assert.Equal(t, 1.0, w.index(t, false, nil))
}
