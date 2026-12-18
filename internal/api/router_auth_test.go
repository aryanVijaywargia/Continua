package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

// newIngestRouter builds the production router. The OTLP and engine routes need no
// setting to answer (#336). The engine control plane runs only on Postgres: on
// SQLite the engine routes answer 501 engine_unavailable (#453).
func newIngestRouter(t *testing.T, token string) (http.Handler, store.Store) {
	t.Helper()

	platformStore := testutil.NewStore(t)
	server := NewServer(platformStore, ingest.NewService(platformStore, ingest.NewProcessor(platformStore)))
	if pgStore, ok := platformStore.(*pg.Store); ok {
		server.engineControl = newEngineControlService(pgStore)
	}
	server.authToken = token
	return newProjectRouter(server, platformStore), platformStore
}

// ingestBody is one batch with a session, a trace, a span, and an event.
func ingestBody(traceID string) string {
	start := time.Now().UTC().Format(time.RFC3339Nano)
	return `{
		"batch_key":"` + traceID + `",
		"traces":[{"trace_id":"` + traceID + `","name":"router auth","session_id":"session-` + traceID + `"}],
		"spans":[{"trace_id":"` + traceID + `","span_id":"span-1","name":"step","start_time":"` + start + `"}],
		"events":[{"trace_id":"` + traceID + `","span_id":"span-1","event_type":"log","message":"hello"}]
	}`
}

func newIngestRequest(traceID string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/v1/ingest", strings.NewReader(ingestBody(traceID)))
	req.Header.Set("Content-Type", "application/json")
	return req
}

// projectRowCounts counts, through the store reads, the rows a project owns in each
// table ingest writes, except ingest_batches, which no read returns. Every table
// references projects, so a project delete that succeeds leaves none of its rows.
func projectRowCounts(t *testing.T, s store.Store, projectID uuid.UUID) map[string]int {
	t.Helper()

	ctx := context.Background()
	scope := store.BoundScope(projectID)
	sessions, err := s.CountSessions(ctx, scope)
	require.NoError(t, err)
	traces, err := s.ListTraces(ctx, scope, 1000, 0, store.SortDirectionDesc)
	require.NoError(t, err)
	counts := map[string]int{"sessions": int(sessions), "traces": len(traces), "spans": 0, "span_events": 0}
	for i := range traces {
		spans, err := s.ListSpanSummariesByTrace(ctx, scope, traces[i].ID)
		require.NoError(t, err)
		events, err := s.ListSpanEventsByTrace(ctx, scope, traces[i].ID)
		require.NoError(t, err)
		counts["spans"] += len(spans)
		counts["span_events"] += len(events)
	}
	return counts
}

// findProject returns the project named name, if one exists.
func findProject(t *testing.T, s store.Store, name string) (store.Project, bool) {
	t.Helper()

	const page = 500
	for offset := int32(0); ; offset += page {
		projects, err := s.ListProjects(context.Background(), page, offset)
		require.NoError(t, err)
		for i := range projects {
			if projects[i].Name == name {
				return projects[i], true
			}
		}
		if len(projects) < page {
			return store.Project{}, false
		}
	}
}

// With CONTINUA_AUTH_TOKEN set, every API route group needs the bearer token,
// and the right token opens each of them. Only the health probe and the
// console's page reads stay open (#282, #536).
func TestNewRouter_TokenGuardsEveryRouteGroup(t *testing.T) {
	const token = "router-auth-token"
	router, platformStore := newIngestRouter(t, token)
	engineRead, engineWrite := http.StatusOK, http.StatusBadRequest
	if _, ok := platformStore.(*pg.Store); !ok {
		engineRead, engineWrite = http.StatusNotImplemented, http.StatusNotImplemented
	}

	routes := []struct {
		name       string
		newRequest func() *http.Request
		want       int
	}{
		{name: "debugger api", want: http.StatusOK, newRequest: func() *http.Request {
			return httptest.NewRequest(http.MethodGet, "/api/traces", nil)
		}},
		{name: "project api", want: http.StatusOK, newRequest: func() *http.Request {
			return httptest.NewRequest(http.MethodGet, "/api/projects", nil)
		}},
		{name: "ingest", want: http.StatusOK, newRequest: func() *http.Request {
			return newIngestRequest("token-" + uuid.NewString())
		}},
		{name: "otlp traces", want: http.StatusOK, newRequest: func() *http.Request {
			body := encodeOTLPExport(t, otlpExportFixture{
				TraceIDHex: newTraceIDHex(),
				Spans:      []otlpSpanFixture{{Name: "root", SpanIDHex: newSpanIDHex()}},
			})
			req := httptest.NewRequest(http.MethodPost, OTLPTracesPath, bytes.NewReader(body))
			req.Header.Set("Content-Type", OTLPTracesContentType)
			return req
		}},
		{name: "engine read", want: engineRead, newRequest: func() *http.Request {
			return httptest.NewRequest(http.MethodGet, "/v1/engine/definitions", nil)
		}},
		{name: "engine write", want: engineWrite, newRequest: func() *http.Request {
			req := httptest.NewRequest(http.MethodPost, "/v1/engine/runs", strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			return req
		}},
		{name: "unknown api path", want: http.StatusNotFound, newRequest: func() *http.Request {
			return httptest.NewRequest(http.MethodGet, "/api/unknown", nil)
		}},
		{name: "page write", want: http.StatusMethodNotAllowed, newRequest: func() *http.Request {
			return httptest.NewRequest(http.MethodPost, "/traces", nil)
		}},
	}
	credentials := []struct {
		name   string
		header map[string]string
	}{
		{name: "no credential"},
		{name: "wrong token", header: map[string]string{"Authorization": "Bearer wrong-token"}},
		{name: "api key header", header: map[string]string{"X-API-Key": token}},
	}

	for _, route := range routes {
		t.Run(route.name, func(t *testing.T) {
			for _, credential := range credentials {
				req := route.newRequest()
				for key, value := range credential.header {
					req.Header.Set(key, value)
				}
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				assert.Equal(t, http.StatusUnauthorized, rec.Code, credential.name)
			}

			req := route.newRequest()
			req.Header.Set("Authorization", "Bearer "+token)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if route.want != 0 {
				assert.Equal(t, route.want, rec.Code, rec.Body.String())
			} else {
				assert.NotEqual(t, http.StatusUnauthorized, rec.Code)
			}
		})
	}

	t.Run("health probe", func(t *testing.T) {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
		assert.Equal(t, http.StatusOK, rec.Code)
	})
}

// A browser cannot send a bearer token on a page load, so with
// CONTINUA_AUTH_TOKEN set the console's pages and assets still load without
// it. They hold no data: the console then sends the token on every API call
// (#536).
func TestNewRouter_TokenLeavesConsolePagesOpen(t *testing.T) {
	router, _ := newIngestRouter(t, "router-auth-token")

	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/", nil),
		httptest.NewRequest(http.MethodHead, "/", nil),
		httptest.NewRequest(http.MethodGet, "/traces/"+uuid.NewString(), nil),
		httptest.NewRequest(http.MethodGet, "/assets/index.js", nil),
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		assert.NotEqual(t, http.StatusUnauthorized, rec.Code, req.Method+" "+req.URL.Path)
	}
}

// The page-read exemption in middleware.BearerToken holds only while every
// API route lives under /api/, /v1/ or /mcp/: a route mounted anywhere else would
// answer a GET without the token.
func TestNewRouter_EveryAPIRouteLivesUnderAPIOrV1(t *testing.T) {
	router, _ := newIngestRouter(t, "router-auth-token")
	routes, ok := router.(chi.Routes)
	require.True(t, ok)

	err := chi.Walk(routes, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if route != "/*" {
			assert.Truef(t, strings.HasPrefix(route, "/api/") || strings.HasPrefix(route, "/v1/") ||
				strings.HasPrefix(route, "/mcp/"), "%s %s", method, route)
		}
		return nil
	})
	require.NoError(t, err)
}

// Without a token the server takes every request with no credential, and the
// API key header an older SDK still sends changes nothing. A request that names
// no project writes to and reads from the default project; it no longer gets
// 400 missing_project_id (#414).
func TestNewRouter_NoTokenUsesDefaultProject(t *testing.T) {
	router, platformStore := newIngestRouter(t, "")
	defaultProject, err := platformStore.GetOrCreateProjectByName(context.Background(), middleware.DefaultProjectName)
	require.NoError(t, err)

	for name, header := range map[string]string{"no credential": "", "api key header": "pk_old_sdk_key"} {
		t.Run(name, func(t *testing.T) {
			traceID := "default-" + uuid.NewString()
			req := newIngestRequest(traceID)
			if header != "" {
				req.Header.Set("X-API-Key", header)
			}
			rec := httptest.NewRecorder()

			router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			id := testutil.TraceByExternalID(t, platformStore, defaultProject.ID, traceID).ID

			readRec := httptest.NewRecorder()
			router.ServeHTTP(readRec, httptest.NewRequest(http.MethodGet, "/api/traces/"+id.String(), nil))
			assert.Equal(t, http.StatusOK, readRec.Code, readRec.Body.String())
		})
	}
}

// X-Continua-Project names the project: a new name creates it on first use,
// and every row the batch writes carries that project's id (#271).
func TestNewRouter_ProjectHeaderWritesToNamedProject(t *testing.T) {
	router, platformStore := newIngestRouter(t, "")
	name := testutil.UniqueID("my-agent")
	_, found := findProject(t, platformStore, name)
	require.False(t, found, "the project must not exist before the first request")

	traceID := "named-" + uuid.NewString()
	req := newIngestRequest(traceID)
	req.Header.Set(middleware.ProjectHeader, name)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	project, found := findProject(t, platformStore, name)
	require.True(t, found)
	id := testutil.TraceByExternalID(t, platformStore, project.ID, traceID).ID
	assert.Equal(t, map[string]int{"sessions": 1, "traces": 1, "spans": 1, "span_events": 1},
		projectRowCounts(t, platformStore, project.ID))

	t.Run("reads see only the named project", func(t *testing.T) {
		named := httptest.NewRequest(http.MethodGet, "/api/traces/"+id.String(), nil)
		named.Header.Set(middleware.ProjectHeader, name)
		namedRec := httptest.NewRecorder()
		router.ServeHTTP(namedRec, named)
		assert.Equal(t, http.StatusOK, namedRec.Code, namedRec.Body.String())

		defaultRec := httptest.NewRecorder()
		router.ServeHTTP(defaultRec, httptest.NewRequest(http.MethodGet, "/api/traces/"+id.String(), nil))
		assert.Equal(t, http.StatusNotFound, defaultRec.Code)
	})
}

// Deleting a project deletes everything it owns.
func TestDeleteProject_RemovesItsData(t *testing.T) {
	router, platformStore := newIngestRouter(t, "")
	ctx := context.Background()
	name := testutil.UniqueID("doomed")
	req := newIngestRequest("doomed-" + uuid.NewString())
	req.Header.Set(middleware.ProjectHeader, name)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	project, found := findProject(t, platformStore, name)
	require.True(t, found)
	require.Equal(t, map[string]int{"sessions": 1, "traces": 1, "spans": 1, "span_events": 1},
		projectRowCounts(t, platformStore, project.ID))

	deleteRec := httptest.NewRecorder()
	router.ServeHTTP(deleteRec, httptest.NewRequest(http.MethodDelete, "/api/projects/"+project.ID.String(), nil))

	require.Equal(t, http.StatusNoContent, deleteRec.Code, deleteRec.Body.String())
	_, err := platformStore.GetProject(ctx, project.ID)
	require.ErrorIs(t, err, store.ErrNotFound)
	assert.Equal(t, map[string]int{"sessions": 0, "traces": 0, "spans": 0, "span_events": 0},
		projectRowCounts(t, platformStore, project.ID))
}

func TestNewRouter_InvalidProjectHeaderIsBadRequest(t *testing.T) {
	handler, _ := newIngestRouter(t, "")

	for _, tt := range []struct{ name, value string }{
		{name: "invalid UTF-8", value: "agent\xff"},
		{name: "control character", value: "a\x01b"},
		{name: "tab", value: "a\tb"},
		{name: "over the limit in characters", value: strings.Repeat("é", store.MaxProjectNameLength+1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/traces", http.NoBody)
			req.Header.Set(middleware.ProjectHeader, tt.value)
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Equal(t, "invalid_project_name", decodeJSONBody[Error](t, rec).Code)
		})
	}
}
