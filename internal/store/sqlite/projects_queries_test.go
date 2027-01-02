package sqlite_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
)

func TestProjectReads(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	older := createProject(t, q, "older", t0)
	newer := createProject(t, q, "newer", t0+1)

	got, err := q.GetProject(ctx, older.ID)
	require.NoError(t, err)
	assert.Equal(t, older, got)
	got, err = q.GetProjectByName(ctx, "newer")
	require.NoError(t, err)
	assert.Equal(t, newer, got)
	_, err = q.GetProject(ctx, newID())
	assert.ErrorIs(t, err, sql.ErrNoRows)
	_, err = q.GetProjectByName(ctx, "missing")
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// A project with no trace lists last_trace_at as 0 (#704).
	row := func(p platformsqlite.Project) platformsqlite.ListProjectsRow {
		return platformsqlite.ListProjectsRow{ID: p.ID, Name: p.Name, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
	}
	tests := []struct {
		limit, offset int64
		want          []platformsqlite.ListProjectsRow
	}{
		{10, 0, []platformsqlite.ListProjectsRow{row(newer), row(older)}},
		{1, 0, []platformsqlite.ListProjectsRow{row(newer)}},
		{1, 1, []platformsqlite.ListProjectsRow{row(older)}},
		{10, 2, []platformsqlite.ListProjectsRow{}},
	}
	for _, tt := range tests {
		list, err := q.ListProjects(ctx, platformsqlite.ListProjectsParams{Limit: tt.limit, Offset: tt.offset})
		require.NoError(t, err)
		assert.Equal(t, tt.want, list, "limit %d offset %d", tt.limit, tt.offset)
	}
}

func TestProjectWrites(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	project := createProject(t, q, "first", t0)
	assert.Equal(t, platformsqlite.Project{ID: project.ID, Name: "first", CreatedAt: t0, UpdatedAt: t0}, project)
	taken := createProject(t, q, "taken", t0)

	_, err := q.CreateProject(ctx, platformsqlite.CreateProjectParams{ID: newID(), Name: "taken", Now: t0})
	assertUniqueViolation(t, err)

	renamed, err := q.UpdateProject(ctx, platformsqlite.UpdateProjectParams{ID: project.ID, Name: "renamed", UpdatedAt: t0 + 5})
	require.NoError(t, err)
	assert.Equal(t, platformsqlite.Project{ID: project.ID, Name: "renamed", CreatedAt: t0, UpdatedAt: t0 + 5}, renamed)
	_, err = q.UpdateProject(ctx, platformsqlite.UpdateProjectParams{ID: project.ID, Name: taken.Name, UpdatedAt: t0})
	assertUniqueViolation(t, err)
	_, err = q.UpdateProject(ctx, platformsqlite.UpdateProjectParams{ID: newID(), Name: "x", UpdatedAt: t0})
	assert.ErrorIs(t, err, sql.ErrNoRows)
}

// TestGetOrCreateProjectByName checks that a name that exists returns its row
// unchanged: the id and time of the second call are not used.
func TestGetOrCreateProjectByName(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, _ := newQueries(t)
	params := platformsqlite.GetOrCreateProjectByNameParams{ID: newID(), Name: "default", Now: t0}

	created, err := q.GetOrCreateProjectByName(ctx, params)
	require.NoError(t, err)
	assert.Equal(t, platformsqlite.Project{ID: params.ID, Name: "default", CreatedAt: t0, UpdatedAt: t0}, created)

	again, err := q.GetOrCreateProjectByName(ctx, platformsqlite.GetOrCreateProjectByNameParams{
		ID: newID(), Name: "default", Now: t0 + 1,
	})
	require.NoError(t, err)
	assert.Equal(t, created, again)
}

// TestDeleteProject checks the row count the store maps to ErrNotFound, and the cascade
// to the project's rows.
func TestDeleteProject(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	q, db := newQueries(t)
	project := createProject(t, q, "doomed", t0)
	kept := createProject(t, q, "kept", t0)
	for _, p := range []platformsqlite.Project{project, kept} {
		session, err := q.GetOrCreateSessionByExternalID(ctx, platformsqlite.GetOrCreateSessionByExternalIDParams{
			ID: newID(), ProjectID: p.ID, ExternalID: "s", Now: t0,
		})
		require.NoError(t, err)
		insertTrace(t, db, p.ID, &session.ID)
		_, err = q.ClaimBatch(ctx, platformsqlite.ClaimBatchParams{
			ID: newID(), ProjectID: p.ID, BatchKey: "b", CreatedAt: t0,
		})
		require.NoError(t, err)
	}

	deleted, err := q.DeleteProject(ctx, project.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)
	deleted, err = q.DeleteProject(ctx, project.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(0), deleted)

	for _, table := range []string{"sessions", "traces", "ingest_batches"} {
		var left, keptRows int
		require.NoError(t, db.QueryRow("SELECT count(*) FROM "+table+" WHERE project_id = ?", project.ID).Scan(&left))
		require.NoError(t, db.QueryRow("SELECT count(*) FROM "+table+" WHERE project_id = ?", kept.ID).Scan(&keptRows))
		assert.Zero(t, left, table)
		assert.Equal(t, 1, keptRows, table)
	}
}
