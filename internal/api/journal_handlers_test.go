package api

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/calls"
	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/policy"
	"github.com/continua-ai/continua/internal/engine/supervisor"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
	"github.com/continua-ai/continua/internal/testutil"
)

// Every engine v2 route of the contract (#583) that no story has built yet reaches the
// handler of its own operation through the chi router, the colon verbs included, and
// answers 501 not_implemented.
func TestEngineV2RoutesAnswerNotImplemented(t *testing.T) {
	t.Parallel()
	platformStore := testutil.NewStore(t)
	router := newProjectRouter(NewServer(platformStore, nil), platformStore)
	run := "/v1/runs/" + uuid.NewString()

	routes := []struct{ method, path, operation string }{
		{http.MethodGet, run + "/undo", "getUndoPlan"},
		{http.MethodPost, run + "/undo", "undoRun"},
		{http.MethodPost, run + "/undo/7:done", "markUndoDone"},
		{http.MethodPost, "/v1/executors/poll", "pollExecutor"},
	}
	for _, route := range routes {
		t.Run(route.operation, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(route.method, route.path, strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			assert.Equal(t, http.StatusNotImplemented, rec.Code, "%s %s", route.method, route.path)
			body := decodeJSONBody[Error](t, rec)
			assert.Equal(t, errNotImplemented, body.Code)
			assert.Equal(t, "Engine v2 does not implement "+route.operation+" yet.", body.Message)

			// A page on another site can send a text body without a preflight.
			if route.method != http.MethodGet {
				req = httptest.NewRequest(route.method, route.path, strings.NewReader(`{}`))
				req.Header.Set("Content-Type", "text/plain")
				rec = httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				assert.Equal(t, http.StatusUnsupportedMediaType, rec.Code, "%s %s", route.method, route.path)
			}
		})
	}
}

// The generated wrapper parses {seq} up to the colon of the verb, so a seq that is
// not a number is a 400 and never reaches the handler.
func TestEngineV2CallSeqMustBeANumber(t *testing.T) {
	t.Parallel()
	platformStore := testutil.NewStore(t)
	router := newProjectRouter(NewServer(platformStore, nil), platformStore)

	rec := call(router, http.MethodPost, "/v1/runs/"+uuid.NewString()+"/calls/seven:complete", `{}`)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	body := decodeJSONBody[Error](t, rec)
	assert.Equal(t, "invalid_request", body.Code)
	assert.Contains(t, body.Message, "seq")
}

// newEngineServer returns a server with engine v2 on the SQLite file at path. Its start
// grace never ends in a test.
func newEngineServer(t *testing.T, path string) (*Server, http.Handler) {
	t.Helper()
	db, err := sqlite.Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	server := NewServer(db, nil)
	server.engine = supervisor.New(db, time.Hour)
	t.Cleanup(server.engine.Close)
	return server, newProjectRouter(server, db)
}

// call sends body to the route, from this machine, and returns the response.
func call(router http.Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "127.0.0.1:52100"
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

// Registering an executor returns it with every field, getExecutor reads it back, and
// registering it again updates it.
func TestRegisterAndGetExecutor(t *testing.T) {
	t.Parallel()
	_, router := newEngineServer(t, filepath.Join(t.TempDir(), "continua.db"))
	assert.Equal(t, http.StatusNotFound, call(router, http.MethodGet, "/v1/executors/shim-1", "").Code)

	rec := call(router, http.MethodPost, "/v1/executors", `{"executor_id":"shim-1","kind":"shim","cwd":"/work","pid_chain":[]}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	registered := decodeJSONBody[Executor](t, rec)
	assert.Equal(t, Executor{
		ExecutorId: "shim-1", Kind: ExecutorKindShim, Cwd: "/work", PidChain: []ProcessIdentity{},
		RegisteredAt: registered.RegisteredAt,
	}, registered)
	assert.WithinDuration(t, time.Now(), registered.RegisteredAt, time.Minute)

	rec = call(router, http.MethodPost, "/v1/executors", `{"executor_id":"shim-1","kind":"shim","cwd":"/other",
		"pid_chain":[{"pid":41,"start_time":1700000000000}],"server":"github","upstream_argv":["npx","-y","server"],
		"upstream_url":"https://mcp.example","upstream_sha256":"`+strings.Repeat("ab", 32)+`","client_info":{"name":"claude-code","version":"2.1"},"capture_group":"pid:41"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	version, server, url, group := "2.1", "github", "https://mcp.example", "pid:41"
	hash := strings.Repeat("ab", 32)
	want := Executor{
		ExecutorId: "shim-1", Kind: ExecutorKindShim, Cwd: "/other",
		PidChain: []ProcessIdentity{{Pid: 41, StartTime: 1700000000000}}, Server: &server,
		UpstreamArgv: &[]string{"npx", "-y", "server"}, UpstreamUrl: &url, UpstreamSha256: &hash,
		ClientInfo: &ClientInfo{Name: "claude-code", Version: &version}, CaptureGroup: &group,
		RegisteredAt: registered.RegisteredAt,
	}
	assert.Equal(t, want, decodeJSONBody[Executor](t, rec))
	rec = call(router, http.MethodGet, "/v1/executors/shim-1", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, want, decodeJSONBody[Executor](t, rec))
}

func TestRegisterExecutorRefusesABadRequest(t *testing.T) {
	t.Parallel()
	_, router := newEngineServer(t, filepath.Join(t.TempDir(), "continua.db"))
	for _, tt := range []struct {
		name, body, code string
		status           int
	}{
		{"not JSON", `{`, "invalid_json", http.StatusBadRequest},
		{"no id", `{"kind":"shim","cwd":"/w","pid_chain":[]}`, "invalid_request", http.StatusBadRequest},
		{"no cwd", `{"executor_id":"s","kind":"shim","pid_chain":[]}`, "invalid_request", http.StatusBadRequest},
		{"no process chain", `{"executor_id":"s","kind":"shim","cwd":"/w"}`, "invalid_request", http.StatusBadRequest},
		{
			"hash of another form", `{"executor_id":"s","kind":"shim","cwd":"/w","pid_chain":[],"upstream_sha256":"AB"}`,
			"invalid_request", http.StatusBadRequest,
		},
		{"unknown kind", `{"executor_id":"s","kind":"http","cwd":"/w","pid_chain":[]}`, "invalid_request", http.StatusBadRequest},
		{
			"unknown run", `{"executor_id":"s","kind":"shim","cwd":"/w","pid_chain":[],"run_id":"` + uuid.NewString() + `"}`,
			"not_found", http.StatusNotFound,
		},
		{
			"too many processes", `{"executor_id":"s","kind":"shim","cwd":"/w","pid_chain":[` +
				strings.Repeat(`{"pid":1,"start_time":1},`, 64) + `{"pid":1,"start_time":1}]}`,
			"invalid_request", http.StatusBadRequest,
		},
	} {
		rec := call(router, http.MethodPost, "/v1/executors", tt.body)
		assert.Equal(t, tt.status, rec.Code, tt.name)
		assert.Equal(t, tt.code, decodeJSONBody[Error](t, rec).Code, tt.name)
	}
	assert.Equal(t, http.StatusNotFound, call(router, http.MethodGet, "/v1/executors/s", "").Code, "nothing was stored")
}

// openAttach attaches the executor over a real connection and returns the open body.
func openAttach(t *testing.T, url, executorID string) io.ReadCloser {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/v1/executors/"+executorID+"/attach", http.NoBody)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	require.Equal(t, http.StatusOK, resp.StatusCode)
	return resp.Body
}

// An attachment stays open past the server's read and write timeouts, with a newline at
// each heartbeat. It ends when the executor closes its connection or the server stops.
func TestAttachExecutor(t *testing.T) {
	t.Parallel()
	server, router := newEngineServer(t, filepath.Join(t.TempDir(), "continua.db"))
	const timeout = 250 * time.Millisecond
	server.attachHeartbeat = timeout / 5
	web := httptest.NewUnstartedServer(router)
	web.Config.ReadTimeout, web.Config.WriteTimeout = timeout, timeout
	web.Start()
	t.Cleanup(web.Close)
	require.Equal(t, http.StatusOK, call(router, http.MethodPost, "/v1/executors",
		`{"executor_id":"shim-1","kind":"shim","cwd":"/work","pid_chain":[]}`).Code)
	attached := func() bool {
		return decodeJSONBody[Executor](t, call(router, http.MethodGet, "/v1/executors/shim-1", "")).Attached
	}

	// Not over the connection, whose write timeout can pass before a slow answer.
	assert.Equal(t, http.StatusNotFound, call(router, http.MethodGet, "/v1/executors/shim-2/attach", "").Code)

	body := openAttach(t, web.URL, "shim-1")
	assert.True(t, attached())
	opened := time.Now()
	for lines := bufio.NewReader(body); time.Since(opened) < 2*timeout; {
		line, err := lines.ReadString('\n')
		require.NoError(t, err, "the stream ended %s after it opened", time.Since(opened))
		require.Equal(t, "\n", line)
	}
	assert.True(t, attached())
	require.NoError(t, body.Close())
	assert.Eventually(t, func() bool { return !attached() }, 10*time.Second, time.Millisecond)

	body = openAttach(t, web.URL, "shim-1")
	assert.True(t, attached())
	server.engine.Stop()
	rest, err := io.ReadAll(body)
	require.NoError(t, err, "the server ends the stream cleanly")
	assert.Empty(t, strings.Trim(string(rest), "\n"))
}

// An attach of an unknown executor, such as one with a wrong id, changes nothing: it
// creates no engine table and leaves the engine to the process that uses it.
func TestAttachUnknownExecutorStartsNothing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "continua.db")
	_, router := newEngineServer(t, path)
	assert.Equal(t, http.StatusNotFound, call(router, http.MethodGet, "/v1/executors/shim-1/attach", "").Code)

	versions, err := sqlite.SchemaVersions(context.Background(), path)
	require.NoError(t, err)
	assert.NotContains(t, versions, "engine")
	other, _ := newEngineServer(t, path)
	require.NoError(t, other.engine.Start(context.Background()))
	assert.Equal(t, http.StatusNotFound, call(router, http.MethodGet, "/v1/executors/shim-1/attach", "").Code)
}

// Of two servers on one SQLite file, the second refuses to register and attach, and still
// reads.
func TestExecutorsOnAServerThatDoesNotOwnTheEngine(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "continua.db")
	_, owner := newEngineServer(t, path)
	_, other := newEngineServer(t, path)
	const executor = `{"executor_id":"shim-1","kind":"shim","cwd":"/work","pid_chain":[]}`
	require.Equal(t, http.StatusOK, call(owner, http.MethodPost, "/v1/executors", executor).Code)

	for _, rec := range []*httptest.ResponseRecorder{
		call(other, http.MethodPost, "/v1/executors", executor),
		call(other, http.MethodGet, "/v1/executors/shim-1/attach", ""),
	} {
		assert.Equal(t, http.StatusConflict, rec.Code)
		assert.Equal(t, "engine_owned_elsewhere", decodeJSONBody[Error](t, rec).Code)
	}
	assert.Equal(t, http.StatusOK, call(other, http.MethodGet, "/v1/executors/shim-1", "").Code)
}

// The first read after an upgrade works: the server migrates the engine tables of the
// older continua first. A server cannot do that while another one owns the engine, and
// says so. Version 0 stands for an older continua.
func TestGetExecutorOnOlderTables(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	server, router := newEngineServer(t, filepath.Join(t.TempDir(), "continua.db"))
	setOlder := func(db store.Store) {
		require.NoError(t, db.(*sqlite.Store).WithEngineTx(ctx, func(tx *sql.Tx, _ store.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO schema_versions (component, version) VALUES ('engine', 0)
				ON CONFLICT (component) DO UPDATE SET version = 0`)
			return err
		}))
	}
	setOlder(server.store)
	rec := call(router, http.MethodGet, "/v1/executors/shim-1", "")
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())

	path := filepath.Join(t.TempDir(), "continua.db")
	owner, _ := newEngineServer(t, path)
	require.NoError(t, owner.engine.Start(ctx))
	setOlder(owner.store)
	_, other := newEngineServer(t, path)
	rec = call(other, http.MethodGet, "/v1/executors/shim-1", "")
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Equal(t, "engine_schema_outdated", decodeJSONBody[Error](t, rec).Code)

	// A server that only reads cannot migrate them either.
	reader := newProjectRouter(NewReadServer(owner.store, testutil.Journal(owner.store)), owner.store)
	rec = call(reader, http.MethodGet, "/v1/runs", "")
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, decodeJSONBody[Error](t, rec).Message, "this command only reads")
}

// A server that stores its data in Postgres has no engine v2, and says so.
func TestServerWithoutEngineV2(t *testing.T) {
	t.Parallel()
	platformStore := testutil.NewStore(t)
	router := newProjectRouter(NewServer(platformStore, nil), platformStore)
	run := "/v1/runs/" + uuid.NewString()
	for _, route := range [][2]string{
		{http.MethodPost, "/v1/executors"},
		{http.MethodGet, "/v1/executors/shim-1"},
		{http.MethodGet, "/v1/executors/shim-1/attach"},
		{http.MethodPost, "/v1/runs"},
		{http.MethodGet, "/v1/runs"},
		{http.MethodGet, run},
		{http.MethodGet, run + "/steps/7"},
		{http.MethodGet, run + "/digest"},
		{http.MethodPost, run + "/finish"},
		{http.MethodPost, run + "/cancel"},
		{http.MethodPost, run + "/fork"},
		{http.MethodPost, run + "/release"},
		{http.MethodPost, run + "/bind"},
		{http.MethodPost, run + "/calls:begin"},
		{http.MethodPost, run + "/calls/7:complete"},
		{http.MethodPost, run + "/calls/7:abandon"},
		{http.MethodPut, run + "/tool-catalogs/github"},
		{http.MethodGet, run + "/tool-catalogs/github"},
		{http.MethodPost, "/v1/calls:resolve"},
		{http.MethodPost, "/v1/calls:withdraw"},
		{http.MethodGet, "/v1/payloads/" + strings.Repeat("ab", 32)},
		{http.MethodGet, "/v1/policy"},
		{http.MethodPut, "/v1/policy"},
		{http.MethodPost, "/v1/policy:test"},
	} {
		rec := call(router, route[0], route[1], `{}`)
		assert.Equal(t, http.StatusNotImplemented, rec.Code, route)
		body := decodeJSONBody[Error](t, rec)
		assert.Equal(t, errEngineUnavailable, body.Code, route)
		assert.Contains(t, body.Message, "DATABASE_URL", route)

		// A page on another site can send a text body without a preflight.
		if route[0] == http.MethodPost {
			req := httptest.NewRequest(route[0], route[1], strings.NewReader(`{}`))
			req.Header.Set("Content-Type", "text/plain")
			rec = httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			assert.Equal(t, http.StatusUnsupportedMediaType, rec.Code, route)
		}
	}
}

// Every error of the engine that a caller can act on has its own code.
func TestEngineV2ErrorCodes(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		err    error
		status int
		code   string
	}{
		{supervisor.ErrOwnedElsewhere, http.StatusConflict, "engine_owned_elsewhere"},
		{fmt.Errorf("%w: %w", journal.ErrSchemaOutdated, supervisor.ErrOwnedElsewhere), http.StatusConflict, "engine_schema_outdated"},
		{journal.ErrSchemaTooNew, http.StatusConflict, "engine_schema_too_new"},
		{journal.ErrNotFound, http.StatusNotFound, "not_found"},
		{journal.ErrGateConflict, http.StatusConflict, "gate_conflict"},
		{journal.ErrTraceHasRun, http.StatusConflict, "trace_has_run"},
		{calls.ErrInvalidCall, http.StatusBadRequest, "invalid_request"},
		{calls.ErrRunEnded, http.StatusConflict, "run_ended"},
		{&calls.RunChangedError{}, http.StatusConflict, "run_changed"},
		{calls.ErrOtherProject, http.StatusConflict, "run_in_other_project"},
		{calls.ErrNotAttached, http.StatusConflict, "executor_not_attached"},
		{calls.ErrRunBusy, http.StatusConflict, "run_busy"},
		{calls.ErrRunTaken, http.StatusConflict, "run_taken"},
		{calls.ErrOtherProgram, http.StatusConflict, "run_has_other_key"},
		{calls.ErrWithdrawn, http.StatusConflict, "call_withdrawn"},
		{calls.ErrAnswerUnread, http.StatusConflict, "answer_unread"},
		{calls.ErrCallIDReused, http.StatusConflict, "client_call_id_reused"},
		{calls.ErrNotHeld, http.StatusConflict, "call_not_held"},
		{calls.ErrInvalidPolicy, http.StatusConflict, "invalid_policy"},
		{&policy.ChangedError{}, http.StatusConflict, "policy_changed"},
		{journal.ErrPayloadTooLarge, http.StatusRequestEntityTooLarge, "payload_too_large"},
		{supervisor.ErrStopping, http.StatusServiceUnavailable, "server_stopping"},
		{&store.ConflictError{Code: "SQLITE_BUSY", Err: errors.New("busy")}, http.StatusServiceUnavailable, "engine_busy"},
		{errors.New("disk I/O error"), http.StatusInternalServerError, "internal_error"},
	} {
		rec := httptest.NewRecorder()
		writeEngineV2Error(rec, httptest.NewRequest(http.MethodGet, "/v1/executors/x", http.NoBody), fmt.Errorf("wrapped: %w", tt.err))
		assert.Equal(t, tt.status, rec.Code, tt.code)
		assert.Equal(t, tt.code, decodeJSONBody[Error](t, rec).Code)
	}
}
