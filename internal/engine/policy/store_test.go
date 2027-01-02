package policy_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

func newEngine(t *testing.T) (*supervisor.Supervisor, *journal.Store) {
	t.Helper()
	db, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	engine := supervisor.New(db, time.Hour)
	t.Cleanup(engine.Close)
	reads, err := engine.Journal(context.Background())
	require.NoError(t, err)
	return engine, reads
}

func TestPut(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	engine, reads := newEngine(t)
	active, err := policy.Active(ctx, reads)
	require.NoError(t, err)
	assert.Zero(t, active.Version)
	parse(t, string(active.Doc)) // the built-in document is a valid one

	const doc = `{"servers": {"s": {"tools": [{"match": "x", "when": {"path": "$.id", "op": "==", "value": 9007199254740993}}]}}}`
	first, err := policy.Put(ctx, engine, 0, parse(t, doc))
	require.NoError(t, err)
	assert.Equal(t, int64(1), first.Version)
	assert.Contains(t, string(first.Doc), "9007199254740993")

	// An equal document is the active version, also from an old base.
	again, err := policy.Put(ctx, engine, 0, parse(t, " "+doc))
	require.NoError(t, err)
	assert.Equal(t, first, again)

	var changed *policy.ChangedError
	_, err = policy.Put(ctx, engine, 0, parse(t, `{}`))
	require.ErrorAs(t, err, &changed)
	assert.Equal(t, policy.ChangedError{Base: 0, Active: 1}, *changed)

	second, err := policy.Put(ctx, engine, 1, parse(t, `{}`))
	require.NoError(t, err)
	assert.Equal(t, int64(2), second.Version)
	third, err := policy.Put(ctx, engine, 2, parse(t, doc))
	require.NoError(t, err)
	assert.Equal(t, int64(3), third.Version, "a document of an earlier version is a new version")

	active, err = policy.Active(ctx, reads)
	require.NoError(t, err)
	assert.Equal(t, third, active)
	require.NoError(t, engine.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
		old, err := tx.Policy(ctx, 1)
		assert.Equal(t, first, old, "an earlier version stays as it was")
		return err
	}))
}

// Of the writers that start from one version, one wins, and each other one hears it.
func TestConcurrentPuts(t *testing.T) {
	t.Parallel()
	engine, reads := newEngine(t)
	const writers = 8
	errs := make([]error, writers)
	var done sync.WaitGroup
	for i := range writers {
		doc := parse(t, fmt.Sprintf(`{"servers": {"s%d": {}}}`, i))
		done.Go(func() { _, errs[i] = policy.Put(context.Background(), engine, 0, doc) })
	}
	done.Wait()
	stored := 0
	for _, err := range errs {
		var changed *policy.ChangedError
		if err == nil {
			stored++
		} else if assert.ErrorAs(t, err, &changed) {
			assert.Equal(t, int64(1), changed.Active)
		}
	}
	assert.Equal(t, 1, stored)
	active, err := policy.Active(context.Background(), reads)
	require.NoError(t, err)
	assert.Equal(t, int64(1), active.Version)
	assert.True(t, json.Valid(active.Doc))
}
