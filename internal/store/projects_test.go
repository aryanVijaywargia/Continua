package store_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
)

// Parallel first requests for a new project name must create one project row,
// and every caller must get that row back.
func TestGetOrCreateProjectByNameCreatesOneRowUnderConcurrency(t *testing.T) {
	const callers = 16
	pool := connectedPool(t, callers)
	ctx := context.Background()
	s := store.New(pool)
	name := testutil.UniqueID("parallel-project")

	ids := make([]uuid.UUID, callers)
	errs := make([]error, callers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			project, err := s.GetOrCreateProjectByName(ctx, name)
			ids[i], errs[i] = project.ID, err
		}()
	}
	close(start)
	wg.Wait()

	for i := range callers {
		require.NoError(t, errs[i])
		assert.Equal(t, ids[0], ids[i], "caller %d got another project", i)
	}
	var rows int
	require.NoError(t, pool.QueryRow(ctx, "SELECT COUNT(*) FROM projects WHERE name = $1", name).Scan(&rows))
	assert.Equal(t, 1, rows)

	again, err := s.GetOrCreateProjectByName(ctx, name)
	require.NoError(t, err)
	assert.Equal(t, ids[0], again.ID)
}

// connectedPool returns a pool that already holds size open connections, so
// that size callers reach the database at the same time instead of queueing
// behind connection setup.
func connectedPool(t *testing.T, size int32) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(testutil.TestDB(t).Config().ConnString())
	require.NoError(t, err)
	cfg.MaxConns = size
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	conns := make([]*pgxpool.Conn, size)
	for i := range conns {
		conns[i], err = pool.Acquire(ctx)
		require.NoError(t, err)
	}
	for _, conn := range conns {
		conn.Release()
	}
	return pool
}

func TestNormalizeProjectName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "plain name", raw: "my-agent", want: "my-agent"},
		{name: "surrounding space is trimmed", raw: " \t my agent \n", want: "my agent"},
		{name: "limit counts characters, not bytes", raw: strings.Repeat("é", store.MaxProjectNameLength), want: strings.Repeat("é", store.MaxProjectNameLength)},
		{name: "empty", raw: "", wantErr: true},
		{name: "only space", raw: " \t ", wantErr: true},
		{name: "over the limit", raw: strings.Repeat("é", store.MaxProjectNameLength+1), wantErr: true},
		{name: "invalid UTF-8", raw: "agent\xff", wantErr: true},
		{name: "NUL", raw: "a\x00b", wantErr: true},
		{name: "tab", raw: "a\tb", wantErr: true},
		{name: "newline", raw: "a\nb", wantErr: true},
		{name: "DEL", raw: "a\x7fb", wantErr: true},
		{name: "C1 control", raw: "a\u0085b", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := store.NormalizeProjectName(tt.raw)
			if tt.wantErr {
				require.ErrorIs(t, err, store.ErrInvalidProjectName)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// A name that another project has gives ErrProjectNameTaken, on create and on rename.
func TestProjectWritesReportTakenName(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	s := store.New(pool)
	taken := testutil.UniqueID("taken")
	_, err := s.CreateProject(ctx, taken)
	require.NoError(t, err)

	_, err = s.CreateProject(ctx, taken)
	require.ErrorIs(t, err, store.ErrProjectNameTaken)

	other, err := s.CreateProject(ctx, testutil.UniqueID("other"))
	require.NoError(t, err)
	_, err = s.UpdateProject(ctx, other.ID, taken)
	require.ErrorIs(t, err, store.ErrProjectNameTaken)
}
