package testutil

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
)

// Journal returns the engine v2 journal on s, or nil when s is Postgres, which has none.
func Journal(s store.Store) *journal.Store {
	db, ok := s.(*sqlite.Store)
	if !ok {
		return nil
	}
	return journal.New(db)
}

// CreateRun writes run, on the trace run.TraceID, and its steps, whose StepKey it sets. The
// trace ends when the status of the run is not open. CreateRun returns the run as it is
// stored.
func CreateRun(t *testing.T, j *journal.Store, run *journal.Run, steps ...journal.Step) journal.Run {
	t.Helper()
	var created journal.Run
	require.NoError(t, j.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) (err error) {
		created, _, err = tx.CreateRun(ctx, run, func() (uuid.UUID, error) { return run.TraceID, nil })
		if err != nil {
			return err
		}
		for i := range steps {
			steps[i].RunID, steps[i].StepKey = created.ID, UniqueID("step")
			if _, err := tx.InsertStep(ctx, &steps[i]); err != nil {
				return err
			}
		}
		if created.Status == journal.RunStatusOpen {
			return nil
		}
		return tx.EndRunTrace(ctx, &created)
	}))
	return created
}
