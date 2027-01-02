package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/api/middleware"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

func TestListSessions_FiltersAndSortsByTraceCount(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID

	lowCount := createSessionRecord(t, s, projectID, "conv-low", "Low", "user-42")
	highCount := createSessionRecord(t, s, projectID, "conv-high", "High", "user-42")
	_ = createSessionRecord(t, s, projectID, "conv-other", "Other", "user-99")

	createSessionTraceRecords(t, s, projectID, lowCount.ID, 1)
	createSessionTraceRecords(t, s, projectID, highCount.ID, 3)

	rec := invokeListSessions(t, server, projectID, ListSessionsParams{
		UserId:  testutil.StrPtr("user-42"),
		SortBy:  testutil.Ptr(TraceCount),
		SortDir: testutil.Ptr(ListSessionsParamsSortDirDesc),
	})
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[SessionList](t, rec)
	assert.Equal(t, 2, resp.Total)
	require.Len(t, resp.Sessions, 2)
	assert.Equal(t, []uuid.UUID{highCount.ID, lowCount.ID}, apiSessionIDs(resp.Sessions))
	require.NotNil(t, resp.Sessions[0].TraceCount)
	assert.Equal(t, 3, *resp.Sessions[0].TraceCount)
	require.NotNil(t, resp.Sessions[1].TraceCount)
	assert.Equal(t, 1, *resp.Sessions[1].TraceCount)
}

func TestListSessions_SearchOverridesSortAndKeepsFilteredTotal(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID

	exact := createSessionRecord(t, s, projectID, "conv-123", "Exact", "user-42")
	prefix := createSessionRecord(t, s, projectID, "conv-1234", "Prefix", "user-42")
	nameOnly := createSessionRecord(t, s, projectID, "sess-001", "conv-123 discussion", "user-42")
	newestNameOnly := createSessionRecord(t, s, projectID, "sess-002", "conv-123 notes", "user-42")

	rec := invokeListSessions(t, server, projectID, ListSessionsParams{
		Q:       testutil.StrPtr("conv-123"),
		SortBy:  testutil.Ptr(CreatedAt),
		SortDir: testutil.Ptr(ListSessionsParamsSortDirAsc),
	})
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[SessionList](t, rec)
	assert.Equal(t, 4, resp.Total)
	assert.Equal(
		t,
		[]uuid.UUID{exact.ID, prefix.ID, newestNameOnly.ID, nameOnly.ID},
		apiSessionIDs(resp.Sessions),
	)
}

func TestGetSession_ProjectScopingReturns404(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectAID := testutil.CreateProject(t, s).ID
	projectBID := testutil.CreateProject(t, s).ID

	session := createSessionRecord(
		t,
		s,
		projectBID,
		"scoped-session",
		"Scoped",
		"user-42",
	)

	rec := invokeGetSession(t, server, projectAID, session.ID)
	require.Equal(t, http.StatusNotFound, rec.Code)

	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "not_found", resp.Code)
}

func TestListSessions_SelectedProjectReturnsOnlyThatProject(t *testing.T) {
	s := testutil.NewStore(t)
	router := newProjectRouter(NewServer(s, nil), s)

	projectAID := testutil.CreateProject(t, s).ID
	projectBID := testutil.CreateProject(t, s).ID

	sessionA := createSessionRecord(t, s, projectAID, "selected-a", "Selected A", "user-a")
	_ = createSessionRecord(t, s, projectBID, "selected-b", "Selected B", "user-b")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sessions?project_id="+projectAID.String(), nil))
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[SessionList](t, rec)
	assert.Equal(t, 1, resp.Total)
	require.Len(t, resp.Sessions, 1)
	assert.Equal(t, sessionA.ID, resp.Sessions[0].Id)
}

func TestGetSessionNarrative_MissingSessionReturns404(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	rec := invokeGetSessionNarrative(t, server, uuid.New(), uuid.New())
	require.Equal(t, http.StatusNotFound, rec.Code)

	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "not_found", resp.Code)
	assert.Equal(t, "Session not found", resp.Message)
}

func TestGetSessionNarrative_ProjectScopingReturns404(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectAID := testutil.CreateProject(t, s).ID
	projectBID := testutil.CreateProject(t, s).ID

	session := createSessionRecord(
		t,
		s,
		projectBID,
		"scoped-narrative",
		"Scoped Narrative",
		"user-42",
	)

	rec := invokeGetSessionNarrative(t, server, projectAID, session.ID)
	require.Equal(t, http.StatusNotFound, rec.Code)

	resp := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "not_found", resp.Code)
}

func TestGetSessionNarrative_ZeroTraceSessionReturnsEmptyNarrative(t *testing.T) {
	s := testutil.NewStore(t)
	server := NewServer(s, nil)

	projectID := testutil.CreateProject(t, s).ID
	session := createSessionRecord(
		t,
		s,
		projectID,
		"narrative-zero",
		"Zero Narrative",
		"user-42",
	)

	rec := invokeGetSessionNarrative(t, server, projectID, session.ID)
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[sessionNarrativeResponse](t, rec)
	assert.Equal(t, 0, resp.Summary.TotalTraceCount)
	assert.Equal(t, 0, resp.Summary.ReturnedTraceCount)
	assert.False(t, resp.Summary.Truncated)
	assert.Nil(t, resp.Summary.StartedAt)
	assert.Nil(t, resp.Summary.LastActivityAt)
	assert.Empty(t, resp.Traces)
}

func invokeListSessions(t *testing.T, server *Server, projectID uuid.UUID, params ListSessionsParams) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	ctx := context.WithValue(req.Context(), middleware.ProjectIDKey, projectID)
	rec := httptest.NewRecorder()

	server.ListSessions(rec, req.WithContext(ctx), params)

	return rec
}

func invokeGetSession(t *testing.T, server *Server, projectID, sessionID uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+sessionID.String(), nil)
	ctx := context.WithValue(req.Context(), middleware.ProjectIDKey, projectID)
	rec := httptest.NewRecorder()

	server.GetSession(rec, req.WithContext(ctx), sessionID, GetSessionParams{})

	return rec
}

func invokeGetSessionNarrative(t *testing.T, server *Server, projectID, sessionID uuid.UUID) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/api/sessions/"+sessionID.String()+"/narrative", nil)
	ctx := context.WithValue(req.Context(), middleware.ProjectIDKey, projectID)
	rec := httptest.NewRecorder()

	server.GetSessionNarrative(rec, req.WithContext(ctx), sessionID, GetSessionNarrativeParams{})

	return rec
}

// createSessionRecord creates a session. The store stamps created_at with the time of
// the write, so sessions created one after another have increasing created_at.
func createSessionRecord(t *testing.T, s store.Store, projectID uuid.UUID, externalID, name, userID string) store.Session {
	t.Helper()

	return testutil.UpsertSession(t, s, projectID, externalID, store.SessionContextParams{
		Name:   &name,
		UserID: &userID,
	})
}

func createSessionTraceRecords(t *testing.T, s store.Store, projectID, sessionID uuid.UUID, count int) {
	t.Helper()

	for range count {
		testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: projectID,
			SessionID: &sessionID,
			TraceID:   uuid.NewString(),
			Name:      testutil.StrPtr("Trace"),
		})
	}
}

func apiSessionIDs(sessions []Session) []uuid.UUID {
	ids := make([]uuid.UUID, len(sessions))
	for i := range sessions {
		ids[i] = sessions[i].Id
	}
	return ids
}
