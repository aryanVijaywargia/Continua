package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestListProjects_ReturnsEveryProject(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	platformStore := pg.New(pool)
	server := NewServer(platformStore, nil)

	// More than one page of the old 500-row limit.
	const projects = 505
	expectedProjectIDs := make(map[string]struct{}, projects)
	for range projects {
		projectID := testutil.CreateTestProject(t, ctx, platformStore.Queries())
		expectedProjectIDs[projectID.String()] = struct{}{}
	}

	rec := httptest.NewRecorder()
	server.ListProjects(rec, httptest.NewRequest(http.MethodGet, "/api/projects", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	resp := decodeJSONBody[ProjectList](t, rec)
	require.GreaterOrEqual(t, len(resp.Projects), len(expectedProjectIDs))
	for _, project := range resp.Projects {
		delete(expectedProjectIDs, project.Id.String())
	}
	assert.Empty(t, expectedProjectIDs)
}

func TestCreateProject_ReturnsProjectWithoutKey(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	platformStore := pg.New(pool)
	server := NewServer(platformStore, nil)
	name := testutil.UniqueID("created")

	rec := invokeCreateProject(t, server, name)

	require.Equal(t, http.StatusCreated, rec.Code, "body: %s", rec.Body.String())
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.ElementsMatch(t, []string{"id", "name", "created_at", "updated_at"}, keysOf(body))
	resp := decodeJSONBody[Project](t, rec)
	assert.Equal(t, name, resp.Name)
	stored, err := platformStore.GetProject(ctx, resp.Id)
	require.NoError(t, err)
	assert.Equal(t, name, stored.Name)
}

// Every name the store cannot hold, or that no one could read back, is the
// client's error: 400, never a 500 from Postgres.
func TestCreateAndUpdateProject_RejectInvalidNames(t *testing.T) {
	pool := testutil.TestDB(t)
	server := NewServer(pg.New(pool), nil)
	project, err := server.store.CreateProject(context.Background(), testutil.UniqueID("rename-target"))
	require.NoError(t, err)

	tests := []struct {
		name string
		body string
	}{
		{name: "empty", body: `{"name":""}`},
		{name: "only space", body: `{"name":"   "}`},
		{name: "NUL", body: `{"name":"a\u0000b"}`},
		{name: "tab", body: `{"name":"a\tb"}`},
		{name: "newline", body: `{"name":"a\nb"}`},
		{name: "over the limit in characters", body: `{"name":"` + strings.Repeat("é", store.MaxProjectNameLength+1) + `"}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			createRec := httptest.NewRecorder()
			server.CreateProject(createRec, httptest.NewRequest(http.MethodPost, "/api/projects", strings.NewReader(tt.body)))
			require.Equal(t, http.StatusBadRequest, createRec.Code, createRec.Body.String())
			assert.Equal(t, "invalid_name", decodeJSONBody[Error](t, createRec).Code)

			updateRec := httptest.NewRecorder()
			server.UpdateProject(updateRec, httptest.NewRequest(http.MethodPatch, "/api/projects/"+project.ID.String(), strings.NewReader(tt.body)), project.ID)
			require.Equal(t, http.StatusBadRequest, updateRec.Code, updateRec.Body.String())
			assert.Equal(t, "invalid_name", decodeJSONBody[Error](t, updateRec).Code)
		})
	}
}

func TestCreateProject_AcceptsLimitInMultibyteCharacters(t *testing.T) {
	pool := testutil.TestDB(t)
	server := NewServer(pg.New(pool), nil)
	prefix := testutil.UniqueID("wide")
	name := prefix + strings.Repeat("é", store.MaxProjectNameLength-utf8.RuneCountInString(prefix))

	rec := invokeCreateProject(t, server, name)

	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	assert.Equal(t, name, decodeJSONBody[Project](t, rec).Name)
}

func TestCreateProject_RejectsTakenName(t *testing.T) {
	pool := testutil.TestDB(t)
	server := NewServer(pg.New(pool), nil)
	name := testutil.UniqueID("taken")
	require.Equal(t, http.StatusCreated, invokeCreateProject(t, server, name).Code)

	rec := invokeCreateProject(t, server, name)

	require.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "project_name_taken", decodeJSONBody[Error](t, rec).Code)
}

func TestUpdateProject_RenamesExisting(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	platformStore := pg.New(pool)
	server := NewServer(platformStore, nil)
	projectID := testutil.CreateTestProject(t, ctx, platformStore.Queries())
	name := testutil.UniqueID("renamed")

	rec := invokeUpdateProject(t, server, projectID, name)

	require.Equal(t, http.StatusOK, rec.Code, "body: %s", rec.Body.String())
	assert.Equal(t, name, decodeJSONBody[Project](t, rec).Name)
}

func TestUpdateProject_RejectsNameOfAnotherProject(t *testing.T) {
	pool := testutil.TestDB(t)
	ctx := context.Background()
	platformStore := pg.New(pool)
	server := NewServer(platformStore, nil)
	other, err := platformStore.CreateProject(ctx, testutil.UniqueID("other"))
	require.NoError(t, err)
	projectID := testutil.CreateTestProject(t, ctx, platformStore.Queries())

	rec := invokeUpdateProject(t, server, projectID, other.Name)

	require.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "project_name_taken", decodeJSONBody[Error](t, rec).Code)
}

func TestUpdateProject_ReturnsNotFoundForUnknownID(t *testing.T) {
	pool := testutil.TestDB(t)
	server := NewServer(pg.New(pool), nil)

	rec := invokeUpdateProject(t, server, uuid.New(), "x")

	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestDeleteProject_ReturnsNotFoundForUnknownID(t *testing.T) {
	pool := testutil.TestDB(t)
	server := NewServer(pg.New(pool), nil)

	missing := uuid.New()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodDelete, "/api/projects/"+missing.String(), nil)
	server.DeleteProject(rec, req, missing)

	require.Equal(t, http.StatusNotFound, rec.Code)
}

func invokeCreateProject(t *testing.T, server *Server, name string) *httptest.ResponseRecorder {
	t.Helper()

	body, err := json.Marshal(CreateProjectRequest{Name: name})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	server.CreateProject(rec, httptest.NewRequest(http.MethodPost, "/api/projects", bytes.NewReader(body)))
	return rec
}

func invokeUpdateProject(t *testing.T, server *Server, projectID uuid.UUID, name string) *httptest.ResponseRecorder {
	t.Helper()

	body, err := json.Marshal(UpdateProjectRequest{Name: name})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPatch, "/api/projects/"+projectID.String(), bytes.NewReader(body))
	server.UpdateProject(rec, req, projectID)
	return rec
}

func keysOf(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	return keys
}
