package store_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/testutil"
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

func TestListSessionsFiltered_ProjectScopingAndStablePagination(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()

	projectAID := testutil.CreateProject(t, s).ID
	projectBID := testutil.CreateProject(t, s).ID

	projectASessionIDs := make([]uuid.UUID, 0, 5)
	for i := 0; i < 5; i++ {
		session := createSession(t, s, projectAID, fmt.Sprintf("stable-%d", i), fmt.Sprintf("Stable %d", i), "user-a")
		projectASessionIDs = append(projectASessionIDs, session.ID)
		createSessionTraces(t, s, projectAID, session.ID, 1)
	}

	otherProjectSession := createSession(t, s, projectBID, "other-project", "Other", "user-b")
	createSessionTraces(t, s, projectBID, otherProjectSession.ID, 3)

	pageOne, err := s.ListSessionsFiltered(ctx, store.SessionFilter{
		Scope:   store.BoundScope(projectAID),
		SortBy:  store.SessionSortByTraceCount,
		SortDir: store.SortDirectionDesc,
		Limit:   2,
		Offset:  0,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(5), pageOne.Total)
	require.Len(t, pageOne.Sessions, 2)

	pageTwo, err := s.ListSessionsFiltered(ctx, store.SessionFilter{
		Scope:   store.BoundScope(projectAID),
		SortBy:  store.SessionSortByTraceCount,
		SortDir: store.SortDirectionDesc,
		Limit:   2,
		Offset:  2,
	})
	require.NoError(t, err)
	require.Len(t, pageTwo.Sessions, 2)

	pageOneIDs := sessionIDs(pageOne.Sessions)
	pageTwoIDs := sessionIDs(pageTwo.Sessions)
	for _, pageTwoID := range pageTwoIDs {
		assert.NotContains(t, pageOneIDs, pageTwoID)
	}
	for _, id := range append(pageOneIDs, pageTwoIDs...) {
		assert.Contains(t, projectASessionIDs, id)
		assert.NotEqual(t, otherProjectSession.ID, id)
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
