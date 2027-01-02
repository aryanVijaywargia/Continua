package journal_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/store"
)

func ptr[T any](v T) *T { return &v }

// The same name and run key return the run that the first create made, and create no
// trace. Without a key, and with another name or key, each create makes a run.
func TestCreateRunIsIdempotentByNameAndKey(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	first := f.createRun(t, func(r *journal.Run) { r.RunKey = ptr("ticket-1") })

	tests := []struct {
		name        string
		runName     string
		key         *string
		wantCreated bool
	}{
		{name: "same name and key", runName: "agent", key: ptr("ticket-1")},
		{name: "same name and key again", runName: "agent", key: ptr("ticket-1")},
		{name: "other key", runName: "agent", key: ptr("ticket-2"), wantCreated: true},
		{name: "other name", runName: "refund", key: ptr("ticket-1"), wantCreated: true},
		{name: "no key", runName: "agent", wantCreated: true},
		{name: "no key again", runName: "agent", wantCreated: true},
	}
	want := 1
	for _, tt := range tests {
		f.write(t, func(ctx context.Context, tx *journal.Tx) {
			r := newRun(f.project)
			r.Name, r.RunKey = tt.runName, tt.key
			run, created, err := tx.CreateRun(ctx, r, newTrace(ctx, tx, f.project))
			require.NoError(t, err)
			assert.Equal(t, tt.wantCreated, created, tt.name)
			if !tt.wantCreated {
				assert.Equal(t, first, run, tt.name)
			}
		})
		if tt.wantCreated {
			want++
		}
		assert.Equal(t, want, f.count(t, "SELECT count(*) FROM engine_runs"), tt.name)
		assert.Equal(t, want, f.count(t, "SELECT count(*) FROM traces"), tt.name)
	}

	got, err := f.j.RunByKey(ctx, f.project, "agent", "ticket-1")
	require.NoError(t, err)
	assert.Equal(t, first, got)
	_, err = f.j.RunByKey(ctx, f.project, "agent", "ticket-3")
	assert.ErrorIs(t, err, journal.ErrNotFound)
}

// A create that cannot have its trace fails and creates no run.
func TestCreateRunNeedsItsOwnTrace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	first := f.createRun(t, nil)
	refused := errors.New("trace refused")
	tests := []struct {
		name     string
		newTrace func() (uuid.UUID, error)
		wantErr  error
	}{
		{name: "the trace of another run", newTrace: func() (uuid.UUID, error) { return first.TraceID, nil }, wantErr: journal.ErrTraceHasRun},
		{name: "no trace", newTrace: func() (uuid.UUID, error) { return uuid.Nil, refused }, wantErr: refused},
	}
	for _, tt := range tests {
		err := f.j.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
			_, _, err := tx.CreateRun(ctx, newRun(f.project), tt.newTrace)
			return err
		})
		require.ErrorIs(t, err, tt.wantErr, tt.name)
		assert.Equal(t, 1, f.count(t, "SELECT count(*) FROM engine_runs"), tt.name)
	}
}

// A run finds its own trace, and the traces that it took in (#735). A trace keeps the first
// run that took it in, and goes with the run.
func TestRunByTrace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	first, second := f.createRun(t, nil), f.createRun(t, nil)
	other, err := f.db.GetOrCreateProjectByName(ctx, "other")
	require.NoError(t, err)
	find := func(project uuid.UUID, trace string) (uuid.UUID, error) {
		var run journal.Run
		err := f.j.WithTx(ctx, func(ctx context.Context, tx *journal.Tx) error {
			var err error
			run, err = tx.RunByTrace(ctx, project, trace)
			return err
		})
		return run.ID, err
	}
	var own string
	require.NoError(t, f.db.ReadDB().QueryRowContext(ctx, "SELECT trace_id FROM traces WHERE id = ?", first.TraceID.String()).Scan(&own))
	got, err := find(f.project, own)
	require.NoError(t, err)
	assert.Equal(t, first.ID, got)

	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		require.NoError(t, tx.TakeTrace(ctx, f.project, "taken", first.ID))
		require.NoError(t, tx.TakeTrace(ctx, f.project, "taken", second.ID))
	})
	got, err = find(f.project, "taken")
	require.NoError(t, err)
	assert.Equal(t, first.ID, got)
	_, err = find(other.ID, "taken")
	require.ErrorIs(t, err, journal.ErrNotFound)

	f.exec(t, "DELETE FROM engine_runs WHERE id = ?", first.ID)
	_, err = find(f.project, "taken")
	require.ErrorIs(t, err, journal.ErrNotFound)
}

// Every field of a run reads back as it was written, at create and after an update.
func TestRunRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	source := f.createRun(t, nil)

	var written *journal.Run
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		output := putPayload(ctx, t, tx, `{"id": 7}`)
		catalog := putPayload(ctx, t, tx, `{"github":"`+strings.Repeat("x", journal.InlineLimit)+`"}`)
		run := newRun(f.project)
		run.RunKey = ptr("ticket-1")
		run.Mode, run.Status = journal.RunModeReplay, journal.RunStatusArmed
		run.SourceRunID, run.ReplayThroughSeq = &source.ID, ptr(int64(3))
		run.Overrides = []journal.RunOverride{{Seq: 2, Output: output}}
		run.CaptureGroup = ptr("pid:42")
		run.Launch = &journal.Launch{Argv: []string{"hermes", "--task", "refund"}, Cwd: "/work"}
		run.Process = &journal.Process{PID: 42, StartTime: 1_700_000_000_000}
		run.PolicyVersion = ptr(int64(2))
		run.ToolCatalog = &catalog
		run.LastCallAt = ptr(tx.Now().Add(-time.Minute))

		created, _, err := tx.CreateRun(ctx, run, func() (uuid.UUID, error) {
			session, err := tx.Platform.UpsertSessionContext(ctx, f.project, "session-1", store.SessionContextParams{})
			run.SessionID = &session.ID
			if err != nil {
				return uuid.Nil, err
			}
			return newTrace(ctx, tx, f.project)()
		})
		require.NoError(t, err)
		require.NotNil(t, created.SessionID)
		run.ID, run.TraceID, run.CreatedAt, run.UpdatedAt = created.ID, created.TraceID, tx.Now(), tx.Now()
		assert.Equal(t, *run, created)
		written = run
	})

	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		written.Status, written.ReplayReleased = journal.RunStatusFailed, true
		written.Output, written.Error = &journal.PayloadRef{Value: json.RawMessage("null"), Size: 4}, ptr("the agent stopped")
		written.Process, written.EndedAt = nil, ptr(tx.Now())
		updated, err := tx.UpdateRun(ctx, written)
		require.NoError(t, err)
		written.UpdatedAt = tx.Now()
		assert.Equal(t, *written, updated)

		got, err := tx.Run(ctx, written.ID)
		require.NoError(t, err)
		assert.Equal(t, *written, got)
		_, err = tx.UpdateRun(ctx, &journal.Run{ID: uuid.New(), Status: journal.RunStatusOpen})
		assert.ErrorIs(t, err, journal.ErrNotFound)
	})
	got, err := f.j.GetRun(ctx, f.project, written.ID)
	require.NoError(t, err)
	assert.Equal(t, journal.RunDetail{Run: *written, Steps: []journal.Step{}, Gates: []journal.Gate{}}, got)
}

// A run belongs to one project: another project does not find it.
func TestListRunsFiltersAndPages(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	other, err := f.db.GetOrCreateProjectByName(ctx, "other")
	require.NoError(t, err)
	open := f.createRun(t, nil)
	failed := f.createRun(t, func(r *journal.Run) { r.Status = journal.RunStatusFailed })
	sdk := f.createRun(t, func(r *journal.Run) { r.Origin, r.Name = journal.RunOriginSDK, "refund" })
	fork := f.createRun(t, func(r *journal.Run) {
		r.Name, r.Status, r.Mode, r.SourceRunID = "fork", journal.RunStatusCompleted, journal.RunModeReplay, &open.ID
	})

	tests := []struct {
		name   string
		filter journal.RunFilter
		want   []uuid.UUID
		total  int
	}{
		{name: "newest first", filter: journal.RunFilter{Limit: 10}, want: []uuid.UUID{fork.ID, sdk.ID, failed.ID, open.ID}, total: 4},
		{name: "status", filter: journal.RunFilter{Status: ptr(journal.RunStatusOpen), Limit: 10}, want: []uuid.UUID{sdk.ID, open.ID}, total: 2},
		{name: "origin", filter: journal.RunFilter{Origin: ptr(journal.RunOriginSDK), Limit: 10}, want: []uuid.UUID{sdk.ID}, total: 1},
		{name: "name", filter: journal.RunFilter{Name: ptr("agent"), Limit: 10}, want: []uuid.UUID{failed.ID, open.ID}, total: 2},
		{name: "forks of a run", filter: journal.RunFilter{SourceRunID: &open.ID, Limit: 10}, want: []uuid.UUID{fork.ID}, total: 1},
		{name: "no fork", filter: journal.RunFilter{SourceRunID: &failed.ID, Limit: 10}, want: []uuid.UUID{}, total: 0},
		{name: "page", filter: journal.RunFilter{Limit: 1, Offset: 2}, want: []uuid.UUID{failed.ID}, total: 4},
		{name: "other project", filter: journal.RunFilter{ProjectID: other.ID, Limit: 10}, want: []uuid.UUID{}, total: 0},
	}
	for _, tt := range tests {
		if tt.filter.ProjectID == uuid.Nil {
			tt.filter.ProjectID = f.project
		}
		list, err := f.j.ListRuns(ctx, tt.filter)
		require.NoError(t, err, tt.name)
		ids := make([]uuid.UUID, 0, len(list.Runs))
		for _, run := range list.Runs {
			ids = append(ids, run.ID)
		}
		assert.Equal(t, tt.want, ids, tt.name)
		assert.Equal(t, tt.total, list.Total, tt.name)
	}

	_, err = f.j.GetRun(ctx, other.ID, open.ID)
	assert.ErrorIs(t, err, journal.ErrNotFound)
}

// An open run shows that a call of it waits for a decision, until the gate is decided or its time is
// over. The stored status stays open, so calls can join the run.
func TestARunWithAPendingGateWaits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	add := func(status journal.RunStatus, change func(g *journal.Gate)) journal.Run {
		run := f.createRun(t, func(r *journal.Run) { r.Status = status })
		f.write(t, func(ctx context.Context, tx *journal.Tx) {
			step, err := tx.InsertStep(ctx, newStep(run.ID, "a"))
			require.NoError(t, err)
			gate := newGate(f.project, &step)
			change(gate)
			_, err = tx.InsertGate(ctx, gate)
			require.NoError(t, err)
		})
		return run
	}
	waits := add(journal.RunStatusOpen, func(*journal.Gate) {})
	decided := add(journal.RunStatusOpen, func(g *journal.Gate) { g.Status = journal.GateStatusApproved })
	expired := add(journal.RunStatusOpen, func(g *journal.Gate) { g.ExpiresAt = time.Now().Add(-time.Minute) })
	ended := add(journal.RunStatusCompleted, func(*journal.Gate) {})
	want := map[uuid.UUID]journal.RunStatus{
		waits.ID: journal.RunStatusWaitingGate, decided.ID: journal.RunStatusOpen,
		expired.ID: journal.RunStatusOpen, ended.ID: journal.RunStatusCompleted,
	}

	assertRunStatuses(t, f.j, f.project, want)
	stored, err := f.j.Run(ctx, waits.ID)
	require.NoError(t, err)
	assert.Equal(t, journal.RunStatusOpen, stored.Status)
}

// assertRunStatuses checks the status of each run of the project, in the list, under each filter and in
// the run itself.
func assertRunStatuses(t *testing.T, j *journal.Store, project uuid.UUID, want map[uuid.UUID]journal.RunStatus, msg ...any) {
	t.Helper()
	ctx := context.Background()
	list := func(status *journal.RunStatus) map[uuid.UUID]journal.RunStatus {
		page, err := j.ListRuns(ctx, journal.RunFilter{ProjectID: project, Status: status, Limit: 20})
		require.NoError(t, err)
		got := map[uuid.UUID]journal.RunStatus{}
		for i := range page.Runs {
			got[page.Runs[i].ID] = page.Runs[i].Status
		}
		assert.Equal(t, len(got), page.Total, msg...)
		return got
	}
	assert.Equal(t, want, list(nil), msg...)
	for _, status := range want {
		of := maps.Clone(want)
		maps.DeleteFunc(of, func(_ uuid.UUID, s journal.RunStatus) bool { return s != status })
		assert.Equal(t, of, list(&status), msg...)
	}
	for id, status := range want {
		detail, err := j.GetRun(ctx, project, id)
		require.NoError(t, err)
		assert.Equal(t, status, detail.Status, msg...)
	}
}

// The list has the step counts of the runs on its page. A step whose result is an error
// counts as failed.
func TestListRunsCountsSteps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	first := f.createRun(t, nil)
	second := f.createRun(t, nil)
	f.createRun(t, nil) // has no step
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		for _, step := range []struct {
			run     uuid.UUID
			key     string
			status  journal.StepStatus
			isError bool
		}{
			{first.ID, "a", journal.StepStatusCompleted, false},
			{first.ID, "b", journal.StepStatusCompleted, true},
			{first.ID, "c", journal.StepStatusFailed, false},
			{first.ID, "d", journal.StepStatusInDoubt, false},
			{second.ID, "a", journal.StepStatusRunning, false},
		} {
			st := newStep(step.run, step.key)
			st.Status, st.IsError = step.status, step.isError
			_, err := tx.InsertStep(ctx, st)
			require.NoError(t, err)
		}
	})

	list, err := f.j.ListRuns(ctx, journal.RunFilter{ProjectID: f.project, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, map[uuid.UUID]journal.StepCounts{
		first.ID: {Total: 4, Failed: 2, InDoubt: 1}, second.ID: {Total: 1},
	}, list.Steps)

	list, err = f.j.ListRuns(ctx, journal.RunFilter{ProjectID: f.project, Limit: 1, Offset: 1})
	require.NoError(t, err)
	assert.Equal(t, map[uuid.UUID]journal.StepCounts{second.ID: {Total: 1}}, list.Steps)
}
