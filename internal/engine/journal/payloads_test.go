package journal_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/store"
)

// A value of up to 16 KiB is stored inline, a larger one once by the SHA-256 of its
// bytes. Both read back whole.
func TestPayloads(t *testing.T) {
	t.Parallel()
	// text is a JSON string of n bytes, its quotes included.
	text := func(n int) string { return `"` + strings.Repeat("x", n-2) + `"` }
	tests := []struct {
		name  string
		value string
		// want is the stored value; empty means value.
		want       string
		wantInline bool
		wantErr    string
	}{
		{name: "compacts the value", value: "{ \"a\": [1, 2] }\n", want: `{"a":[1,2]}`, wantInline: true},
		{name: "null", value: "null", wantInline: true},
		{name: "16 KiB is inline", value: text(journal.InlineLimit), wantInline: true},
		{name: "one byte more is stored by hash", value: text(journal.InlineLimit + 1)},
		{name: "8 MiB is stored by hash", value: text(journal.MaxPayloadBytes)},
		{name: "one byte more is refused", value: text(journal.MaxPayloadBytes + 1), wantErr: journal.ErrPayloadTooLarge.Error()},
		{name: "not JSON", value: `{"a":`, wantErr: "payload is not JSON"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t)
			if tt.want == "" {
				tt.want = tt.value
			}
			prepared, err := journal.PreparePayload(json.RawMessage(tt.value))
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				assert.Equal(t, tt.wantErr == journal.ErrPayloadTooLarge.Error(), errors.Is(err, journal.ErrPayloadTooLarge))
				return
			}
			require.NoError(t, err)
			// The second put finds the value stored.
			var ref journal.PayloadRef
			for range 2 {
				f.write(t, func(ctx context.Context, tx *journal.Tx) {
					ref, err = tx.PutPayload(ctx, prepared)
					require.NoError(t, err)
				})
			}

			assert.Equal(t, int64(len(tt.want)), ref.Size)
			assert.Equal(t, tt.wantInline, ref.SHA256 == "")
			stored := f.count(t, "SELECT count(*) FROM engine_payloads")
			if tt.wantInline {
				assert.Zero(t, stored)
				assert.Equal(t, tt.want, string(ref.Value))
			} else {
				assert.Equal(t, 1, stored)
				body, err := f.j.Payload(ctx, ref.SHA256)
				require.NoError(t, err)
				assert.Equal(t, tt.want, string(body))
			}
			f.write(t, func(ctx context.Context, tx *journal.Tx) {
				value, err := tx.Value(ctx, ref)
				require.NoError(t, err)
				assert.Equal(t, tt.want, string(value))
			})
		})
	}
}

// stored returns a JSON value that the journal stores by hash. Values of other names
// have other hashes.
func stored(name string) string {
	return fmt.Sprintf(`{%q:%q}`, name, strings.Repeat("x", journal.InlineLimit))
}

// exec runs query in one write transaction of the file.
func (f fixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	require.NoError(t, f.db.WithEngineTx(context.Background(), func(tx *sql.Tx, _ store.Tx) error {
		_, err := tx.Exec(query, args...)
		return err
	}))
}

// requirePayloads checks which of refs the file still stores.
func (f fixture) requirePayloads(t *testing.T, want bool, refs ...journal.PayloadRef) {
	t.Helper()
	for _, ref := range refs {
		_, err := f.j.Payload(context.Background(), ref.SHA256)
		if want {
			require.NoError(t, err, ref.SHA256)
		} else {
			require.ErrorIs(t, err, journal.ErrNotFound, ref.SHA256)
		}
	}
}

// Retention deletes each payload that no run, step or gate references, and keeps each one
// that a column holds, also in an open run whose step is in_doubt. More payloads than one
// transaction deletes all go.
func TestDeleteUnreferencedPayloads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	var referenced, unreferenced []journal.PayloadRef
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		put := func(name string) *journal.PayloadRef {
			ref := putPayload(ctx, t, tx, stored(name))
			referenced = append(referenced, ref)
			return &ref
		}
		r := newRun(f.project)
		r.ToolCatalog, r.Output = put("catalog"), put("run output")
		r.Overrides = []journal.RunOverride{{Seq: 1, Output: *put("override")}}
		run, _, err := tx.CreateRun(ctx, r, newTrace(ctx, tx, f.project))
		require.NoError(t, err)
		s := newStep(run.ID, "a")
		s.Status, s.Input, s.EffectiveInput, s.Output = journal.StepStatusInDoubt, put("input"), put("edited"), put("output")
		step, err := tx.InsertStep(ctx, s)
		require.NoError(t, err)
		_, err = tx.InsertStep(ctx, newStep(run.ID, "b"))
		require.NoError(t, err)
		g := newGate(f.project, &step)
		g.Input = put("gate input")
		g.Decision = &journal.GateDecision{
			ID: "d1", Verdict: journal.GateVerdictSupplyResult, Scope: journal.GateScopeOnce,
			EditedInput: put("gate edit"), SuppliedOutput: put("gate result"), DecidedBy: "local", DecidedAt: tx.Now(),
		}
		_, err = tx.InsertGate(ctx, g)
		require.NoError(t, err)
		for i := range 150 {
			unreferenced = append(unreferenced, putPayload(ctx, t, tx, stored(fmt.Sprint("orphan ", i))))
		}
	})

	deleted, err := f.j.DeleteUnreferencedPayloads(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(len(unreferenced)), deleted)
	f.requirePayloads(t, false, unreferenced...)
	f.requirePayloads(t, true, referenced...)
	deleted, err = f.j.DeleteUnreferencedPayloads(ctx)
	require.NoError(t, err)
	assert.Zero(t, deleted)
}

// Two runs that store the same value share its payload. It stays while one of them uses
// it, and goes with the last one.
func TestAPayloadThatAnotherRunUsesStays(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	runs := []journal.Run{f.createRun(t, nil), f.createRun(t, func(r *journal.Run) { r.Name = "fork" })}
	var shared journal.PayloadRef
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		for _, run := range runs {
			s := newStep(run.ID, "a")
			shared = putPayload(ctx, t, tx, stored("result"))
			s.Status, s.Output = journal.StepStatusCompleted, &shared
			_, err := tx.InsertStep(ctx, s)
			require.NoError(t, err)
		}
	})
	require.Equal(t, 1, f.count(t, "SELECT count(*) FROM engine_payloads"))

	f.exec(t, "DELETE FROM traces WHERE id = ?", runs[0].TraceID)
	deleted, err := f.j.DeleteUnreferencedPayloads(ctx)
	require.NoError(t, err)
	assert.Zero(t, deleted)
	f.requirePayloads(t, true, shared)

	f.exec(t, "DELETE FROM traces WHERE id = ?", runs[1].TraceID)
	deleted, err = f.j.DeleteUnreferencedPayloads(ctx)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)
	assert.Zero(t, f.count(t, "SELECT count(*) FROM engine_payloads"))
}

// Retention on a file that no engine write touched deletes nothing and creates no engine
// table.
func TestDeleteUnreferencedPayloadsCreatesNoTable(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	deleted, err := f.j.DeleteUnreferencedPayloads(context.Background())
	require.NoError(t, err)
	assert.Zero(t, deleted)
	assert.Empty(t, engineTables(t, f.db))
	_, recorded := engineVersion(t, f.path)
	assert.False(t, recorded)
}

// An AI thread about a run, and one whose tool read the run, go when the run goes, also
// when its trace stays (#684). The threads about other things stay.
func TestDeletingARunDeletesTheAIThreadsThatReadIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	run := f.createRun(t, nil)
	other := f.createRun(t, func(r *journal.Run) { r.Name = "other" })
	now := time.Now().UTC()
	thread := func(kind, id string) uuid.UUID {
		th := store.AIThread{ID: uuid.New(), ProjectID: f.project, ScopeKind: kind, ScopeID: id, CreatedAt: now, UpdatedAt: now}
		require.NoError(t, f.db.CreateAIThread(ctx, &th))
		return th.ID
	}
	reader := thread("project", "")
	aiRun := store.AIRun{ID: uuid.New(), ThreadID: reader, Mode: "fast", Status: "running", Provider: "p", Model: "m", StartedAt: now}
	read := store.AIStep{RunID: aiRun.ID, Seq: 1, ThreadID: reader, Kind: "tool", SourceIDs: []uuid.UUID{run.ID}, CreatedAt: now}
	require.NoError(t, f.db.CreateAIRun(ctx, &aiRun, "runs", &read))
	gone := []uuid.UUID{thread("run", run.ID.String()), reader}
	kept := []uuid.UUID{thread("run", other.ID.String()), thread("trace", run.TraceID.String()), thread("project", "")}

	f.exec(t, "DELETE FROM engine_runs WHERE id = ?", run.ID)
	assert.Equal(t, 1, f.count(t, fmt.Sprintf("SELECT count(*) FROM traces WHERE id = '%s'", run.TraceID)))
	scope := store.BoundScope(f.project)
	for _, id := range gone {
		_, err := f.db.GetAIThread(ctx, scope, id)
		require.ErrorIs(t, err, store.ErrNotFound)
	}
	for _, id := range kept {
		_, err := f.db.GetAIThread(ctx, scope, id)
		require.NoError(t, err)
	}
}
