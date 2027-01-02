package journal_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// A value of up to 16 KiB is stored inline, a larger one, or one that nests too deep for
// SQLite, once by the SHA-256 of its bytes. Both read back whole.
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
		{name: "500 levels are inline", value: strings.Repeat("[", 500) + strings.Repeat("]", 500), wantInline: true},
		{name: "one level more is stored by hash", value: strings.Repeat(`{"a":`, 501) + "1" + strings.Repeat("}", 501)},
		{name: "many lists beside each other are inline", value: "[" + strings.Repeat("[],", 600) + "[]]", wantInline: true},
		{name: "brackets in a text are inline", value: `"\"` + strings.Repeat("[", 600) + `\\"`, wantInline: true},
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

// A stored value whose bytes changed is an error for a read and for a replay, not a value.
func TestADamagedPayload(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	p, err := journal.PreparePayload(json.RawMessage(stored("result")))
	require.NoError(t, err)
	var ref journal.PayloadRef
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		ref, err = tx.PutPayload(ctx, p)
		require.NoError(t, err)
	})
	f.exec(t, `UPDATE engine_payloads SET body = CAST(replace(body, 'xx', 'xy') AS BLOB) WHERE sha256 = ?`, ref.SHA256)

	_, err = f.j.Payload(ctx, ref.SHA256)
	require.ErrorIs(t, err, journal.ErrPayloadDamaged)
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		_, err := tx.Value(ctx, ref)
		require.ErrorIs(t, err, journal.ErrPayloadDamaged)
	})

	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		_, err := tx.PutPayload(ctx, p)
		require.NoError(t, err)
	})
	f.requirePayloads(t, true, ref) // the same value again repairs it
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
// that a column holds, also in an open run whose step is in_doubt. It checks more payloads
// than one transaction checks.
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
		s.UndoState, s.UndoSpec = journal.UndoStateAvailable, &journal.UndoSpec{Tool: "revert", Args: put("undo args")}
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

// Retention looks each payload up in the index of each reference column, and reads the
// payloads of one page only: it reads no other row while the journal's writes wait. It
// does so on a new file, and on one with statistics of many steps.
func TestRetentionQueriesSearchTheIndexes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	run := f.createRun(t, nil)
	source, err := os.ReadFile("../../../db/platform/queries/engine/payloads.sql")
	require.NoError(t, err)
	const lookup = " USING COVERING INDEX idx_engine_%s_sha256 (<expr>=?)"
	tests := []struct {
		query string
		want  []string
	}{
		{"PayloadPage :many", []string{"SEARCH engine_payloads USING COVERING INDEX sqlite_autoindex_engine_payloads_1 (sha256>?)"}},
		{"DeleteUnreferencedPayloads :execrows", []string{
			"SEARCH engine_payloads USING COVERING INDEX sqlite_autoindex_engine_payloads_1 (sha256>? AND sha256<?)",
			"SEARCH engine_steps" + fmt.Sprintf(lookup, "steps_input"),
			"SEARCH engine_steps" + fmt.Sprintf(lookup, "steps_effective_input"),
			"SEARCH engine_steps" + fmt.Sprintf(lookup, "steps_output"),
			"SEARCH engine_steps" + fmt.Sprintf(lookup, "steps_undo_args"),
			"SEARCH engine_gates" + fmt.Sprintf(lookup, "gates_input"),
			"SEARCH engine_gates" + fmt.Sprintf(lookup, "gates_edited_input"),
			"SEARCH engine_gates" + fmt.Sprintf(lookup, "gates_supplied_output"),
			"SEARCH engine_runs" + fmt.Sprintf(lookup, "runs_tool_catalog"),
			"SEARCH engine_runs" + fmt.Sprintf(lookup, "runs_output"),
			"SCAN r USING INDEX idx_engine_runs_overrides",
		}},
	}
	check := func(file string) {
		for _, tt := range tests {
			_, query, found := strings.Cut(string(source), "-- name: "+tt.query+"\n")
			require.True(t, found, tt.query)
			query, _, _ = strings.Cut(query, ";\n")
			arg := regexp.MustCompile(`sqlc\.arg\(\w+\)`)
			args := make([]any, len(arg.FindAllString(query, -1)))
			rows, err := f.db.ReadDB().QueryContext(ctx, "EXPLAIN QUERY PLAN "+arg.ReplaceAllString(query, "?"), args...)
			require.NoError(t, err)
			var plan []string
			for rows.Next() {
				var id, parent, notUsed int
				var detail string
				require.NoError(t, rows.Scan(&id, &parent, &notUsed, &detail))
				plan = append(plan, detail)
			}
			require.NoError(t, rows.Err())
			require.NoError(t, rows.Close())
			for _, want := range tt.want {
				assert.Contains(t, strings.Join(plan, "\n"), want, "%s, %s", tt.query, file)
			}
		}
	}
	check("new file")

	f.exec(t, `WITH RECURSIVE n (seq) AS (SELECT 1 UNION ALL SELECT seq + 1 FROM n WHERE seq < 2000)
		INSERT INTO engine_steps (run_id, seq, step_key, kind, effect, status, span_id, input_ref, output_ref)
		SELECT ?, seq, seq, 'mcp', 'write', 'completed', seq, '{"value":1,"size_bytes":1}',
			iif(seq % 10 = 0, json_object('sha256', printf('%064d', seq), 'size_bytes', 20000), '{"value":2,"size_bytes":1}')
		FROM n`, run.ID.String())
	f.exec(t, "ANALYZE")
	check("with statistics")
}

// Retention runs in the group transaction of other writes, after the writes queued before
// it and before those queued after it. A payload referenced before it stays. A payload
// whose last reference went before it goes. A payload that a write puts again after it is
// stored again, so no reference is left without its payload.
func TestRetentionInAGroupOfWrites(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		f := newFixture(t)
		run := f.createRun(t, nil)
		prepare := func(name string) *journal.PreparedPayload {
			p, err := journal.PreparePayload(json.RawMessage(stored(name)))
			require.NoError(t, err)
			return p
		}
		a, b, c := prepare("a"), prepare("b"), prepare("c")
		var held journal.Step
		f.write(t, func(ctx context.Context, tx *journal.Tx) {
			for _, p := range []*journal.PreparedPayload{a, b} {
				_, err := tx.PutPayload(ctx, p)
				require.NoError(t, err)
			}
			ref, err := tx.PutPayload(ctx, c)
			require.NoError(t, err)
			s := newStep(run.ID, "holds c")
			s.Output = &ref
			held, err = tx.InsertStep(ctx, s)
			require.NoError(t, err)
		})
		reference := func(key string, p *journal.PreparedPayload) func(context.Context, *journal.Tx) error {
			return func(ctx context.Context, tx *journal.Tx) error {
				ref, err := tx.PutPayload(ctx, p)
				if err != nil {
					return err
				}
				s := newStep(run.ID, key)
				s.Input = &ref
				_, err = tx.InsertStep(ctx, s)
				return err
			}
		}
		dropC := func(ctx context.Context, tx *journal.Tx) error {
			st, err := tx.Step(ctx, held.RunID, held.Seq)
			if err != nil {
				return err
			}
			st.Output = nil
			_, err = tx.UpdateStep(ctx, &st)
			return err
		}

		release := f.holdWriter(t)
		var wg sync.WaitGroup
		write := func(fn func(context.Context, *journal.Tx) error) {
			wg.Go(func() { assert.NoError(t, f.j.WithTx(ctx, fn)) })
			synctest.Wait()
		}
		write(reference("uses a", a))
		write(dropC)
		var deleted int64
		wg.Go(func() {
			var err error
			deleted, err = f.j.DeleteUnreferencedPayloads(ctx)
			assert.NoError(t, err)
		})
		synctest.Wait()
		write(reference("uses b", b))
		release()
		wg.Wait()

		assert.Equal(t, int64(2), deleted, "b and c")
		ref := func(p *journal.PreparedPayload) journal.PayloadRef { return journal.PayloadRef{SHA256: p.SHA256()} }
		f.requirePayloads(t, true, ref(a), ref(b))
		f.requirePayloads(t, false, ref(c))
	})
}
