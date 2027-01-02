package api_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// =============================================================================
// Spec 5: Sessions UI - API Tests
// =============================================================================
// These tests verify sessions API behavior as specified in specs/sessions-ui/spec.md

func TestSessionDetail_ReturnsSession(t *testing.T) {
	// Scenario: Session detail endpoint
	// WHEN GET /api/sessions/{id} is called
	// THEN the session is returned with all fields

	ctx := context.Background()
	s := testutil.NewStore(t)

	projectID := testutil.CreateProject(t, s).ID

	// Create a session
	session := testutil.UpsertSession(t, s, projectID, "test-session-"+uuid.New().String()[:8], store.SessionContextParams{
		Name:   testutil.StrPtr("Test Session"),
		UserID: testutil.StrPtr("user-123"),
	})

	// Verify session was created
	assert.NotEqual(t, uuid.Nil, session.ID)
	assert.Equal(t, projectID, session.ProjectID)
	require.NotNil(t, session.Name)
	assert.Equal(t, "Test Session", *session.Name)
	require.NotNil(t, session.UserID)
	assert.Equal(t, "user-123", *session.UserID)

	loaded, err := s.GetSessionWithTraceCount(ctx, store.BoundScope(projectID), session.ID)
	require.NoError(t, err)
	assert.Equal(t, session.ExternalID, loaded.ExternalID)
}

func TestSessionDetail_Returns404ForUnknownSession(t *testing.T) {
	// Scenario: Session detail endpoint returns 404 for unknown session
	// WHEN GET /api/sessions/{id} is called with unknown ID
	// THEN 404 is returned

	ctx := context.Background()
	s := testutil.NewStore(t)

	projectID := testutil.CreateProject(t, s).ID
	unknownID := uuid.New()
	_, err := s.GetSessionWithTraceCount(ctx, store.BoundScope(projectID), unknownID)

	// Should return not found
	assert.Error(t, err)
	assert.ErrorIs(t, err, store.ErrNotFound)
}

func TestSessionList_IncludesTraceCounts(t *testing.T) {
	// Scenario: Session list includes trace counts
	// WHEN GET /api/sessions is called
	// THEN each session includes id, name, user_id, trace_count, and created_at

	ctx := context.Background()
	s := testutil.NewStore(t)

	projectID := testutil.CreateProject(t, s).ID

	// Create session
	session := testutil.UpsertSession(t, s, projectID, "test-session-"+uuid.New().String()[:8], store.SessionContextParams{
		Name:   testutil.StrPtr("Test Session"),
		UserID: testutil.StrPtr("user-123"),
	})

	// Create traces for the session
	for i := 0; i < 3; i++ {
		testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: projectID,
			SessionID: &session.ID,
			TraceID:   "trace-" + uuid.New().String()[:8],
			Name:      testutil.StrPtr("trace " + string(rune('A'+i))),
		})
	}

	// Get sessions with trace count
	sessions, err := s.ListSessionsWithTraceCount(ctx, store.BoundScope(projectID), 10, 0)
	require.NoError(t, err)

	require.Len(t, sessions, 1)
	assert.Equal(t, session.ID, sessions[0].ID)
	assert.Equal(t, session.ExternalID, sessions[0].ExternalID)
	assert.Equal(t, int64(3), sessions[0].TraceCount, "trace_count should be 3")
}

func TestSessionTraceCount_ComputedCorrectly(t *testing.T) {
	// Scenario: trace_count computed per session
	// WHEN a session is returned from the API
	// THEN trace_count equals the count of traces with the same session_id and project_id

	ctx := context.Background()
	s := testutil.NewStore(t)

	projectID := testutil.CreateProject(t, s).ID

	// Create two sessions
	session1 := testutil.UpsertSession(t, s, projectID, "session-1-"+uuid.New().String()[:8], store.SessionContextParams{
		Name: testutil.StrPtr("Session 1"),
	})

	session2 := testutil.UpsertSession(t, s, projectID, "session-2-"+uuid.New().String()[:8], store.SessionContextParams{
		Name: testutil.StrPtr("Session 2"),
	})

	// Create 5 traces for session1
	for i := 0; i < 5; i++ {
		testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: projectID,
			SessionID: &session1.ID,
			TraceID:   "trace-s1-" + string(rune('A'+i)),
			Name:      testutil.StrPtr("trace"),
		})
	}

	// Create 2 traces for session2
	for i := 0; i < 2; i++ {
		testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: projectID,
			SessionID: &session2.ID,
			TraceID:   "trace-s2-" + string(rune('A'+i)),
			Name:      testutil.StrPtr("trace"),
		})
	}

	// Get sessions with trace counts
	sessions, err := s.ListSessionsWithTraceCount(ctx, store.BoundScope(projectID), 10, 0)
	require.NoError(t, err)

	require.Len(t, sessions, 2)

	// Find each session in response
	sessionCounts := make(map[uuid.UUID]int64)
	for _, sess := range sessions {
		sessionCounts[sess.ID] = sess.TraceCount
	}

	assert.Equal(t, int64(5), sessionCounts[session1.ID], "session1 should have 5 traces")
	assert.Equal(t, int64(2), sessionCounts[session2.ID], "session2 should have 2 traces")
}

func TestSessionWithZeroTraces_AppearsInList(t *testing.T) {
	// Scenario: Session with zero traces
	// WHEN a session has no traces
	// THEN it appears in the sessions list with trace_count=0

	ctx := context.Background()
	s := testutil.NewStore(t)

	projectID := testutil.CreateProject(t, s).ID

	// Create session with no traces
	session := testutil.UpsertSession(t, s, projectID, "empty-session-"+uuid.New().String()[:8], store.SessionContextParams{
		Name: testutil.StrPtr("Empty Session"),
	})

	sessions, err := s.ListSessionsWithTraceCount(ctx, store.BoundScope(projectID), 10, 0)
	require.NoError(t, err)

	require.Len(t, sessions, 1)
	assert.Equal(t, session.ID, sessions[0].ID)
	assert.Equal(t, int64(0), sessions[0].TraceCount, "trace_count should be 0")
}

func TestSessionList_Pagination(t *testing.T) {
	// Scenario: Sessions pagination
	// WHEN more sessions exist than page size
	// THEN pagination controls are shown

	ctx := context.Background()
	s := testutil.NewStore(t)

	projectID := testutil.CreateProject(t, s).ID

	// Create 25 sessions
	for i := 0; i < 25; i++ {
		testutil.UpsertSession(t, s, projectID, "session-"+uuid.New().String()[:8], store.SessionContextParams{Name: testutil.StrPtr("Session " + string(rune('A'+i)))})
	}

	// First page
	sessions1, err := s.ListSessionsWithTraceCount(ctx, store.BoundScope(projectID), 10, 0)
	require.NoError(t, err)
	assert.Len(t, sessions1, 10, "first page should have 10 sessions")

	// Second page
	sessions2, err := s.ListSessionsWithTraceCount(ctx, store.BoundScope(projectID), 10, 10)
	require.NoError(t, err)
	assert.Len(t, sessions2, 10, "second page should have 10 sessions")

	// No duplicates between pages
	page1IDs := make(map[uuid.UUID]bool)
	for _, sess := range sessions1 {
		page1IDs[sess.ID] = true
	}
	for _, sess := range sessions2 {
		assert.False(t, page1IDs[sess.ID], "page2 should not contain duplicates from page1")
	}
}
