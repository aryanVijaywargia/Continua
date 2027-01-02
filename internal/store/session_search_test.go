package store_test

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

func TestListSessionsFiltered_CreatedAtSortAndTotal(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	older := createSession(t, s, projectID, "sess-older", "Older", "user-1")
	middle := createSession(t, s, projectID, "sess-middle", "Middle", "user-1")
	newer := createSession(t, s, projectID, "sess-newer", "Newer", "user-1")
	require.True(t, older.CreatedAt.Before(middle.CreatedAt) && middle.CreatedAt.Before(newer.CreatedAt))

	defaultResult, err := s.ListSessionsFiltered(ctx, store.SessionFilter{
		Scope:  store.BoundScope(projectID),
		Limit:  10,
		Offset: 0,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(3), defaultResult.Total)
	assert.Equal(t, []uuid.UUID{newer.ID, middle.ID, older.ID}, sessionIDs(defaultResult.Sessions))

	ascendingResult, err := s.ListSessionsFiltered(ctx, store.SessionFilter{
		Scope:   store.BoundScope(projectID),
		SortBy:  store.SessionSortByCreatedAt,
		SortDir: store.SortDirectionAsc,
		Limit:   10,
		Offset:  0,
	})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{older.ID, middle.ID, newer.ID}, sessionIDs(ascendingResult.Sessions))
}

func TestListSessionsFiltered_TraceCountSort(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	zero := createSession(t, s, projectID, "sess-zero", "Zero", "user-1")
	one := createSession(t, s, projectID, "sess-one", "One", "user-1")
	two := createSession(t, s, projectID, "sess-two", "Two", "user-1")

	createSessionTraces(t, s, projectID, one.ID, 1)
	createSessionTraces(t, s, projectID, two.ID, 2)

	descending, err := s.ListSessionsFiltered(ctx, store.SessionFilter{
		Scope:   store.BoundScope(projectID),
		SortBy:  store.SessionSortByTraceCount,
		SortDir: store.SortDirectionDesc,
		Limit:   10,
		Offset:  0,
	})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{two.ID, one.ID, zero.ID}, sessionIDs(descending.Sessions))

	ascending, err := s.ListSessionsFiltered(ctx, store.SessionFilter{
		Scope:   store.BoundScope(projectID),
		SortBy:  store.SessionSortByTraceCount,
		SortDir: store.SortDirectionAsc,
		Limit:   10,
		Offset:  0,
	})
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{zero.ID, one.ID, two.ID}, sessionIDs(ascending.Sessions))
}

func TestListSessionsFiltered_SearchRankingAndUserFilter(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	exact := createSession(t, s, projectID, "conv-123", "Exact", "user-42")
	prefix := createSession(t, s, projectID, "conv-1234", "Prefix", "user-42")
	nameOnly := createSession(t, s, projectID, "sess-001", "conv-123 discussion", "user-42")
	_ = createSession(t, s, projectID, "conv-1239", "Filtered Out", "user-99")

	result, err := s.ListSessionsFiltered(ctx, store.SessionFilter{
		Scope:   store.BoundScope(projectID),
		Query:   "conv-123",
		UserID:  "user-42",
		SortBy:  store.SessionSortByCreatedAt,
		SortDir: store.SortDirectionAsc,
		Limit:   10,
		Offset:  0,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(3), result.Total)
	assert.Equal(t, []uuid.UUID{exact.ID, prefix.ID, nameOnly.ID}, sessionIDs(result.Sessions))
}

func TestListSessionsFiltered_SearchMatchesUserID(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	matching := createSession(t, s, projectID, "sess-alpha", "Alpha", "demo-user-42")
	_ = createSession(t, s, projectID, "sess-beta", "Beta", "demo-user-99")

	result, err := s.ListSessionsFiltered(ctx, store.SessionFilter{
		Scope:  store.BoundScope(projectID),
		Query:  "demo-user-42",
		Limit:  10,
		Offset: 0,
	})
	require.NoError(t, err)

	assert.Equal(t, int64(1), result.Total)
	require.Len(t, result.Sessions, 1)
	assert.Equal(t, matching.ID, result.Sessions[0].ID)
}

func TestListSessionsFiltered_SearchMatchesSessionID(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	matching := createSession(t, s, projectID, "sess-alpha", "Alpha", "demo-user-42")
	_ = createSession(t, s, projectID, "sess-beta", "Beta", "demo-user-99")

	result, err := s.ListSessionsFiltered(ctx, store.SessionFilter{
		Scope:  store.BoundScope(projectID),
		Query:  matching.ID.String(),
		Limit:  10,
		Offset: 0,
	})
	require.NoError(t, err)

	assert.Equal(t, int64(1), result.Total)
	require.Len(t, result.Sessions, 1)
	assert.Equal(t, matching.ID, result.Sessions[0].ID)
}

// LIKE wildcards in the query match only themselves (#381).
func TestListSessionsFiltered_SearchWildcardsMatchLiterally(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	projectID := testutil.CreateProject(t, s).ID

	literal := createSession(t, s, projectID, "sess_1", "50% done", "")
	_ = createSession(t, s, projectID, "sessx1", "500 done", "")

	for _, query := range []string{"_", "%", "sess_1", "50%"} {
		t.Run(query, func(t *testing.T) {
			result, err := s.ListSessionsFiltered(ctx, store.SessionFilter{
				Scope: store.BoundScope(projectID),
				Query: query,
				Limit: 10,
			})
			require.NoError(t, err)
			assert.Equal(t, int64(1), result.Total)
			assert.Equal(t, []uuid.UUID{literal.ID}, sessionIDs(result.Sessions))
		})
	}
}

// The store gives every row of one transaction the same created_at, so sessions
// written together tie on trace_count and created_at. The pages then follow the s.id
// tie-break: they neither overlap nor skip a session.
func TestListSessionsFiltered_ProjectScopingAndStablePagination(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()

	projectAID := testutil.CreateProject(t, s).ID
	projectBID := testutil.CreateProject(t, s).ID

	sessions := make([]store.Session, 5)
	require.NoError(t, s.WithTx(ctx, func(tx store.Tx) error {
		for i := range sessions {
			var err error
			sessions[i], err = tx.UpsertSessionContext(ctx, projectAID, fmt.Sprintf("stable-%d", i), store.SessionContextParams{})
			if err != nil {
				return err
			}
		}
		return nil
	}))
	idsAsc := make([]uuid.UUID, len(sessions))
	for i := range sessions {
		require.Equal(t, sessions[0].CreatedAt, sessions[i].CreatedAt, "the sessions must tie on created_at")
		createSessionTraces(t, s, projectAID, sessions[i].ID, 1)
		idsAsc[i] = sessions[i].ID
	}
	slices.SortFunc(idsAsc, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
	idsDesc := slices.Clone(idsAsc)
	slices.Reverse(idsDesc)

	otherProjectSession := createSession(t, s, projectBID, "other-project", "Other", "user-b")
	createSessionTraces(t, s, projectBID, otherProjectSession.ID, 3)

	for _, tt := range []struct {
		name    string
		sortBy  store.SessionSortBy
		sortDir store.SortDirection
		want    []uuid.UUID
	}{
		{name: "trace count", sortBy: store.SessionSortByTraceCount, sortDir: store.SortDirectionDesc, want: idsDesc},
		{name: "created at descending", sortBy: store.SessionSortByCreatedAt, sortDir: store.SortDirectionDesc, want: idsDesc},
		{name: "created at ascending", sortBy: store.SessionSortByCreatedAt, sortDir: store.SortDirectionAsc, want: idsAsc},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var got []uuid.UUID
			for offset := int32(0); offset < 6; offset += 2 {
				page, err := s.ListSessionsFiltered(ctx, store.SessionFilter{
					Scope:   store.BoundScope(projectAID),
					SortBy:  tt.sortBy,
					SortDir: tt.sortDir,
					Limit:   2,
					Offset:  offset,
				})
				require.NoError(t, err)
				assert.Equal(t, int64(5), page.Total)
				got = append(got, sessionIDs(page.Sessions)...)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}

// createSession creates a session. The store stamps created_at with the time of the
// write, so sessions created one after another have increasing created_at.
func createSession(t *testing.T, s store.Store, projectID uuid.UUID, externalID, name, userID string) store.Session {
	t.Helper()
	return testutil.UpsertSession(t, s, projectID, externalID, store.SessionContextParams{
		Name:   optionalString(name),
		UserID: optionalString(userID),
	})
}

func createSessionTraces(t *testing.T, s store.Store, projectID, sessionID uuid.UUID, count int) {
	t.Helper()
	for i := range count {
		testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: projectID,
			SessionID: &sessionID,
			TraceID:   fmt.Sprintf("trace-%s-%d", sessionID, i),
			Name:      testutil.StrPtr(fmt.Sprintf("Trace %d", i)),
		})
	}
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}
