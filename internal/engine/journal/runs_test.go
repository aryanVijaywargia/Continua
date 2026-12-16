package journal_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/store"
)

func ptr[T any](v T) *T { return &v }

// The same name and run key return the run that the first create made. Without a key,
// and with another name or key, each create makes a run.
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
		{name: "other key", runName: "agent", key: ptr("ticket-2"), wantCreated: true},
		{name: "other name", runName: "refund", key: ptr("ticket-1"), wantCreated: true},
		{name: "no key", runName: "agent", wantCreated: true},
		{name: "no key again", runName: "agent", wantCreated: true},
	}
	for _, tt := range tests {
		f.write(t, func(ctx context.Context, tx *journal.Tx) {
			r, err := newRun(ctx, tx, f.project)
			require.NoError(t, err)
			r.Name, r.RunKey = tt.runName, tt.key
			run, created, err := tx.CreateRun(ctx, r)
			require.NoError(t, err)
			assert.Equal(t, tt.wantCreated, created, tt.name)
			if !tt.wantCreated {
				assert.Equal(t, first, run, tt.name)
			}
		})
	}
	runs, err := f.j.ListRuns(ctx, journal.RunFilter{ProjectID: f.project, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, 5, runs.Total)
}

// Every field of a run reads back as it was written, at create and after an update.
func TestRunRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	source := f.createRun(t, nil)

	var written *journal.Run
	f.write(t, func(ctx context.Context, tx *journal.Tx) {
		session, err := tx.Platform.UpsertSessionContext(ctx, f.project, "session-1", store.SessionContextParams{})
		require.NoError(t, err)
		output, err := tx.PutPayload(ctx, json.RawMessage(`{"id": 7}`))
		require.NoError(t, err)
		catalog, err := tx.PutPayload(ctx, json.RawMessage(`{"github":"`+strings.Repeat("x", journal.InlineLimit)+`"}`))
		require.NoError(t, err)
		run, err := newRun(ctx, tx, f.project)
		require.NoError(t, err)
		run.RunKey = ptr("ticket-1")
		run.Mode, run.Status = journal.RunModeReplay, journal.RunStatusArmed
		run.SourceRunID, run.ReplayThroughSeq = &source.ID, ptr(int64(3))
		run.Overrides = []journal.RunOverride{{Seq: 2, Output: output}}
		run.CaptureGroup = ptr("pid:42")
		run.Launch = &journal.Launch{Argv: []string{"hermes", "--task", "refund"}, Cwd: "/work"}
		run.Process = &journal.Process{PID: 42, StartTime: 1_700_000_000_000}
		run.PolicyVersion = ptr(int64(2))
		run.ToolCatalog = &catalog
		run.SessionID = &session.ID
		run.LastCallAt = ptr(tx.Now().Add(-time.Minute))

		created, _, err := tx.CreateRun(ctx, run)
		require.NoError(t, err)
		run.ID, run.CreatedAt, run.UpdatedAt = created.ID, tx.Now(), tx.Now()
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

	tests := []struct {
		name   string
		filter journal.RunFilter
		want   []uuid.UUID
		total  int
	}{
		{name: "newest first", filter: journal.RunFilter{Limit: 10}, want: []uuid.UUID{sdk.ID, failed.ID, open.ID}, total: 3},
		{name: "status", filter: journal.RunFilter{Status: ptr(journal.RunStatusOpen), Limit: 10}, want: []uuid.UUID{sdk.ID, open.ID}, total: 2},
		{name: "origin", filter: journal.RunFilter{Origin: ptr(journal.RunOriginSDK), Limit: 10}, want: []uuid.UUID{sdk.ID}, total: 1},
		{name: "name", filter: journal.RunFilter{Name: ptr("agent"), Limit: 10}, want: []uuid.UUID{failed.ID, open.ID}, total: 2},
		{name: "page", filter: journal.RunFilter{Limit: 1, Offset: 1}, want: []uuid.UUID{failed.ID}, total: 3},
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
