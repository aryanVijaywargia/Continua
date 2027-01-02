package sqlite

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store"
)

// payloadTestStore returns a store with a project, a function that stores the input of a
// span of it, and one that counts the spans that a search of payload text finds.
func payloadTestStore(t *testing.T) (*Store, uuid.UUID, func(id, input string), func(query string) int) {
	t.Helper()
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	created, err := s.CreateProject(ctx, "payload")
	require.NoError(t, err)
	project := created.ID
	name := "t1"
	var trace store.Trace
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) (err error) {
		trace, err = tx.UpsertTrace(ctx, &store.UpsertTraceParams{ProjectID: project, TraceID: name, Name: &name, Status: "running"})
		return err
	}))
	put := func(id, input string) {
		require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
			err := tx.UpsertSpan(ctx, &store.UpsertSpanParams{
				ProjectID: project, TraceID: trace.ID, SpanID: id, Name: id, Type: "llm", Status: "completed",
				Level: "default", StartTime: trace.ServerReceivedAt, Input: json.RawMessage(input),
			})
			if err != nil {
				return err
			}
			return tx.RollupTrace(ctx, trace.ID)
		}))
	}
	find := func(query string) int {
		matches, err := s.SearchSpans(ctx, store.SpanSearch{Scope: store.BoundScope(project), Query: query, Limit: 10, InPayloads: true})
		require.NoError(t, err)
		return len(matches)
	}
	return s, project, put, find
}

// A span that changes between the read of a batch and its write keeps none of the read
// text: a new span gets a document marked changed, and the next batch reads it again.
func TestPayloadBatchSkipsSpansThatChanged(t *testing.T) {
	ctx := context.Background()
	s, project, put, find := payloadTestStore(t)
	put("s1", `"old words"`)
	put("s2", `"other words"`)
	ready, err := s.preparePayloadIndex(ctx, project, false, time.Now().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, ready)

	read, err := readPayloadBatch(ctx, s.q, project, false)
	require.NoError(t, err)
	texts := map[int64]string{}
	for _, span := range read.fresh {
		texts[span.RowID] = store.PayloadText(nil, span.Input, span.Output)
	}
	put("s1", `"new words"`)
	require.NoError(t, s.writeTx(ctx, func(tx *Tx) error { return tx.writePayloadBatch(ctx, project, read, texts) }))
	assert.Zero(t, find("old"))
	assert.Equal(t, 1, find("other"))
	coverage, err := s.payloadCoverage(ctx, project, false)
	require.NoError(t, err)
	assert.Equal(t, 0.5, coverage)

	coverage, err = s.IndexPayloads(ctx, project, false, nil, time.Minute)
	require.NoError(t, err)
	assert.Equal(t, 1.0, coverage)
	assert.Equal(t, 1, find("new"))
}

// One catch-up runs for a project at a time. Another caller waits for it, and then gets
// the coverage only.
func TestPayloadIndexCatchesUpOnceAtATime(t *testing.T) {
	ctx := context.Background()
	s, project, put, find := payloadTestStore(t)
	put("s1", `"alpha"`)
	lock, _ := s.payloadLocks.LoadOrStore(project, make(chan struct{}, 1))
	busy := lock.(chan struct{})
	busy <- struct{}{}
	second := make(chan float64, 1)
	go func() {
		coverage, err := s.IndexPayloads(ctx, project, false, nil, time.Minute)
		assert.NoError(t, err)
		second <- coverage
	}()
	assert.Never(t, func() bool { return len(second) > 0 }, 100*time.Millisecond, 10*time.Millisecond)
	<-busy
	assert.Zero(t, <-second, "the second caller indexes nothing")
	coverage, err := s.IndexPayloads(ctx, project, false, nil, time.Minute)
	require.NoError(t, err)
	assert.Equal(t, 1.0, coverage)
	assert.Equal(t, 1, find("alpha"))
}
