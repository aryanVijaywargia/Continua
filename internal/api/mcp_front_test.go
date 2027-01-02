package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
	"github.com/aryanvijaywargia/continua/internal/engine/upstreams"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

const frontTimeout = 10 * time.Second

// The two revisions of MCP that the front serves: with an initialize and a session, and with
// neither.
const (
	sessionVersion     = "2025-11-25"
	sessionlessVersion = "2026-07-28"
)

// frontFixture is a server with engine v2 and its MCP front, and the MCP server "toy" behind
// the front.
type frontFixture struct {
	server *Server
	router http.Handler
	// url is the address of the continua server.
	url string
	// writes counts the runs of the tools append and hold. A call of hold waits for release,
	// and signals cancelled when its caller cancels it first.
	writes    atomic.Int32
	holding   chan struct{}
	cancelled chan struct{}
	release   chan struct{}
	released  sync.Once
}

// releaseHold lets the calls of hold end.
func (f *frontFixture) releaseHold() {
	f.released.Do(func() { close(f.release) })
}

type appendArgs struct {
	Line string `json:"line"`
}

func newFrontFixture(t *testing.T) *frontFixture {
	t.Helper()
	db, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, db.Close()) })
	server := NewServer(db, nil)
	// A short start grace: an executor that ended is gone soon after the start.
	server.engine = supervisor.New(db, 50*time.Millisecond)
	t.Cleanup(server.engine.Close)
	router := newProjectRouter(server, db)
	server.mcpServersFile = filepath.Join(t.TempDir(), "mcp-servers.json")
	f := &frontFixture{server: server, router: router, holding: make(chan struct{}, 10), cancelled: make(chan struct{}, 10), release: make(chan struct{})}

	toy := mcp.NewServer(&mcp.Implementation{Name: "toy", Version: "1.0.0"}, nil)
	mcp.AddTool(toy, &mcp.Tool{Name: "append"}, func(_ context.Context, _ *mcp.CallToolRequest, args appendArgs) (*mcp.CallToolResult, any, error) {
		f.writes.Add(1)
		return textResult("appended " + args.Line), nil, nil
	})
	// hold is a write that takes its time, and does not stop when its caller cancels it.
	mcp.AddTool(toy, &mcp.Tool{Name: "hold"}, func(ctx context.Context, _ *mcp.CallToolRequest, args appendArgs) (*mcp.CallToolResult, any, error) {
		f.holding <- struct{}{}
		select {
		case <-f.release:
		case <-ctx.Done():
			f.cancelled <- struct{}{}
			<-f.release
		}
		f.writes.Add(1)
		return textResult("held " + args.Line), nil, nil
	})
	// toy serves both revisions. The SDK serves 2026-07-28 only without sessions, so the
	// sessions of 2025-11-25 go to sessions-toy.
	for name, stateless := range map[string]bool{"toy": true, "sessions-toy": false} {
		upstream := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return toy },
			&mcp.StreamableHTTPOptions{Stateless: stateless}))
		t.Cleanup(upstream.Close)
		require.NoError(t, upstreams.New(server.mcpServersFile).Add(&upstreams.Server{Name: name, URL: upstream.URL + "/mcp"}))
	}

	t.Cleanup(f.releaseHold) // before the upstreams close, which waits for the calls
	front := httptest.NewServer(router)
	t.Cleanup(front.Close)
	t.Cleanup(server.StopMCPFront) // before the server and the engine close
	f.url = front.URL
	return f
}

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

// connect opens an MCP client session on the path of the front, with the protocol version.
func (f *frontFixture) connect(t *testing.T, path, version string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "agent-" + version, Version: "1.0.0"}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), frontTimeout)
	defer cancel()
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: f.url + path, MaxRetries: -1},
		&mcp.ClientSessionOptions{ProtocolVersion: version})
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	require.Equal(t, version, session.InitializeResult().ProtocolVersion)
	return session
}

// callText makes a tools/call and returns the text of its result.
func callText(t *testing.T, session *mcp.ClientSession, tool, line string) (text string, isError bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), frontTimeout)
	defer cancel()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: appendArgs{Line: line}})
	require.NoError(t, err)
	var texts []string
	for _, content := range result.Content {
		if c, ok := content.(*mcp.TextContent); ok {
			texts = append(texts, c.Text)
		}
	}
	return strings.Join(texts, "\n"), result.IsError
}

// runs returns the runs of the journal, with their steps.
func (f *frontFixture) runs(t *testing.T) []RunDetail {
	t.Helper()
	list := decodeOK[RunList](t, call(f.router, http.MethodGet, "/v1/runs", ""))
	details := make([]RunDetail, 0, len(list.Runs))
	for _, run := range list.Runs {
		details = append(details, decodeOK[RunDetail](t, call(f.router, http.MethodGet, "/v1/runs/"+run.Id.String(), "")))
	}
	return details
}

func decodeOK[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, "%.500s", rec.Body.String())
	return decodeJSONBody[T](t, rec)
}

// A client on each revision of MCP completes a tools/call through the front, and the journal
// has each call as a completed step of the server toy (#585).
func TestMCPFrontServesBothProtocolVersions(t *testing.T) {
	f := newFrontFixture(t)
	clients := []struct{ version, server string }{
		{sessionVersion, "sessions-toy"}, {sessionVersion, "toy"}, {sessionlessVersion, "toy"},
	}
	for _, c := range clients {
		session := f.connect(t, "/mcp/"+c.server, c.version)
		text, isError := callText(t, session, "append", c.version)
		assert.False(t, isError)
		assert.Equal(t, "appended "+c.version, text)
	}
	assert.EqualValues(t, len(clients), f.writes.Load())

	runs := f.runs(t)
	require.Len(t, runs, len(clients), "each session is a run")
	got := make([]string, 0, len(runs))
	for _, run := range runs {
		require.Len(t, run.Steps, 1)
		step := run.Steps[0]
		assert.Equal(t, StepStatusCompleted, step.Status)
		assert.Equal(t, "append", *step.Tool)
		got = append(got, run.Name+" "+*step.Server)
	}
	assert.ElementsMatch(t, []string{
		"agent-" + sessionVersion + " sessions-toy", "agent-" + sessionVersion + " toy", "agent-" + sessionlessVersion + " toy",
	}, got, "a run has the name of its client")
}

// The run key of the path names one run for every session. A session after the end of the
// first gets the recorded result of an equal call, and the write does not run again.
func TestMCPFrontRunKey(t *testing.T) {
	f := newFrontFixture(t)
	first := f.connect(t, "/mcp/r/ticket-7/toy", sessionVersion)
	text, _ := callText(t, first, "append", "x")
	assert.Equal(t, "appended x", text)
	// A new pass gets only the outcomes of the agents that are gone.
	require.NoError(t, first.Close())
	executor := *f.runs(t)[0].Steps[0].ExecutorId
	require.Eventually(t, func() bool { return f.server.engine.Liveness(executor) == supervisor.LivenessGone },
		frontTimeout, 10*time.Millisecond)

	second := f.connect(t, "/mcp/r/ticket-7/toy", sessionlessVersion)
	text, isError := callText(t, second, "append", "x")
	assert.False(t, isError)
	assert.Contains(t, text, "appended x")
	assert.EqualValues(t, 1, f.writes.Load(), "the recorded write does not run again")

	runs := f.runs(t)
	require.Len(t, runs, 1)
	assert.Equal(t, "ticket-7", runs[0].Name)
	assert.Equal(t, "ticket-7", *runs[0].RunKey)
}

// A client that cancels a write while it runs, or leaves, does not make it run twice: the
// next equal call of its session gets the recorded result, or is denied. The cancel reaches
// the upstream before the write ends: notifications/cancelled before 2026-07-28, the end of
// the request after. TestMCPFrontLostAnswer has the other order.
func TestMCPFrontCancelledWrite(t *testing.T) {
	// The SDK cancels a call of a session only in a server with sessions.
	for version, server := range map[string]string{sessionVersion: "sessions-toy", sessionlessVersion: "toy"} {
		t.Run(version, func(t *testing.T) {
			f := newFrontFixture(t)
			require.Equal(t, http.StatusOK, call(f.router, http.MethodPut, "/v1/policy", `{"base_version":0,"doc":{"defaults":{"hold_for":"1s"}}}`).Code)
			session := f.connect(t, "/mcp/"+server, version)
			ctx, cancel := context.WithCancel(t.Context())
			called := make(chan error, 1)
			go func() {
				_, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "hold", Arguments: appendArgs{Line: "x"}})
				called <- err
			}()
			waitFor(t, f.holding)
			cancel()
			require.Error(t, <-called)
			if version == sessionVersion {
				waitFor(t, f.cancelled) // notifications/cancelled
			} else {
				f.requireStep(t, StepStatusInDoubt) // the shim records it at once
			}
			f.releaseHold()
			require.Eventually(t, func() bool { return f.writes.Load() == 1 }, frontTimeout, time.Millisecond)

			// Before 2026-07-28 the result can come after the cancel, and continua keeps it for
			// the next equal call. Without it the outcome is unknown, and the call waits on an
			// in_doubt gate. After the hold (#589) the model hears that the write may have run, and
			// must not make it another way.
			text, isError := callText(t, session, "hold", "x")
			assert.EqualValues(t, 1, f.writes.Load(), "the write runs once")
			if !isError {
				assert.Contains(t, text, "held x", "the recorded result")
			} else {
				assert.Contains(t, text, "may have run")
				assert.Contains(t, text, "do not do it another way")
			}
		})
	}
}

// The client leaves while its write waits for an approval. The gate stays, and after the approval
// the next equal call of the client takes it over and runs once (#589).
func TestMCPFrontClientLeavesTheHold(t *testing.T) {
	f := newFrontFixture(t)
	recorder := &rawClient{t: t, url: f.url + "/mcp/toy"}
	recorder.initialize()
	resp, err := recorder.post(t.Context(), appendCall(2))
	require.NoError(t, err)
	require.Contains(t, recorder.answer(resp), "appended x")
	// The armed replay holds the writes of the next client.
	decodeOK[ForkRunResponse](t, call(f.router, http.MethodPost, "/v1/runs/"+f.runs(t)[0].Id.String()+"/fork", `{}`))

	c := &rawClient{t: t, url: f.url + "/mcp/toy"}
	c.initialize()
	ctx, cancel := context.WithCancel(t.Context())
	left := make(chan struct{})
	go func() {
		defer close(left)
		if resp, err := c.post(ctx, appendCall(2)); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}()
	gates := func(status string) []Gate {
		return decodeOK[GateList](t, call(f.router, http.MethodGet, "/v1/gates?status="+status, "")).Gates
	}
	require.Eventually(t, func() bool { return len(gates("pending")) == 1 }, frontTimeout, 10*time.Millisecond)
	cancel()
	<-left
	f.requireStep(t, StepStatusAbandoned)
	require.Len(t, gates("pending"), 1, "the gate stays")
	assert.EqualValues(t, 1, f.writes.Load())

	gate := gates("pending")[0]
	decodeOK[Gate](t, call(f.router, http.MethodPost, "/v1/gates/"+gate.Id+"/decision", `{"decision_id":"1","verdict":"approve"}`))
	resp, err = c.post(t.Context(), appendCall(3))
	require.NoError(t, err)
	assert.Contains(t, c.answer(resp), "appended x")
	assert.EqualValues(t, 2, f.writes.Load(), "the write runs once")
	consumed := gates("consumed")
	require.Len(t, consumed, 1)
	assert.Equal(t, gate.Id, consumed[0].Id)
}

// A person edits the arguments of a call through the front: these run, and the client hears it (#596).
func TestMCPFrontEditedApproval(t *testing.T) {
	f := newFrontFixture(t)
	require.Equal(t, http.StatusOK, call(f.router, http.MethodPut, "/v1/policy",
		`{"base_version":0,"doc":{"servers":{"toy":{"tools":[{"match":"append","verdict":"require_approval"}]}}}}`).Code)
	session := f.connect(t, "/mcp/toy", sessionlessVersion)
	answered := make(chan string, 1)
	go func() {
		text, _ := callText(t, session, "append", "x")
		answered <- text
	}()
	var pending []Gate
	require.Eventually(t, func() bool {
		pending = decodeOK[GateList](t, call(f.router, http.MethodGet, "/v1/gates?status=pending", "")).Gates
		return len(pending) == 1
	}, frontTimeout, 10*time.Millisecond)
	decodeOK[Gate](t, call(f.router, http.MethodPost, "/v1/gates/"+pending[0].Id+"/decision",
		`{"decision_id":"1","verdict":"approve","edited_args":{"line":"y"}}`))
	assert.Equal(t, "Continua: a person edited the arguments of this call before it ran.\nappended y", waitFor(t, answered))
	assert.EqualValues(t, 1, f.writes.Load())
}

// A client that leaves in the middle of a call, without a cancel, gets the recorded result in
// its next equal call.
func TestMCPFrontClientLeavesMidCall(t *testing.T) {
	f := newFrontFixture(t)
	c := &rawClient{t: t, url: f.url + "/mcp/toy"}
	c.initialize()

	ctx, cancel := context.WithCancel(t.Context())
	left := make(chan struct{})
	go func() {
		defer close(left)
		resp, err := c.post(ctx, holdCall(2))
		if err == nil {
			defer func() { _ = resp.Body.Close() }()
			_, err = io.ReadAll(resp.Body)
		}
		assert.Error(t, err, "the client left before the answer")
	}()
	waitFor(t, f.holding)
	cancel()
	<-left
	f.releaseHold()
	f.requireNoRunningStep(t)

	resp, err := c.post(t.Context(), holdCall(3))
	require.NoError(t, err)
	answer := c.answer(resp)
	assert.Contains(t, answer, `"id":3`)
	assert.Contains(t, answer, "held x")
	assert.EqualValues(t, 1, f.writes.Load(), "the write runs once")
}

// A client gives a write up and does not say so: it keeps the stream open, and sends no
// notifications/cancelled. It makes the write again while the first one runs. The write runs once,
// and the second call hears what happened to it (#780). A call after the answer runs again.
func TestMCPFrontSilentTimeout(t *testing.T) {
	f := newFrontFixture(t)
	c := &rawClient{t: t, url: f.url + "/mcp/toy"}
	c.initialize()
	dropped, err := c.post(t.Context(), holdCall(2))
	require.NoError(t, err)
	defer func() { _ = dropped.Body.Close() }()
	waitFor(t, f.holding)
	// The front starts the stream of a call when its session has the call.
	again, err := c.post(t.Context(), holdCall(3))
	require.NoError(t, err)
	f.releaseHold()
	answer := c.answer(again)
	assert.Contains(t, answer, "This call did not run")
	assert.Contains(t, answer, "It went to the MCP server once")
	assert.Contains(t, answer, "held x")
	assert.Contains(t, answer, `"isError":true`)
	assert.EqualValues(t, 1, f.writes.Load(), "the write runs once")

	wanted, err := c.post(t.Context(), holdCall(4))
	require.NoError(t, err)
	answer = c.answer(wanted)
	assert.Contains(t, answer, "held x")
	assert.NotContains(t, answer, "did not run")
	assert.EqualValues(t, 2, f.writes.Load(), "the client asked for a second write")
}

// Equal calls of one client at the same time: each call that says that it ran did, and each
// other one says that it did not (#780).
func TestMCPFrontEqualCallsAtOnce(t *testing.T) {
	f := newFrontFixture(t)
	for _, version := range []string{sessionVersion, sessionlessVersion} {
		session := f.connect(t, "/mcp/toy", version)
		var ran, denied atomic.Int32
		before := f.writes.Load()
		var callers sync.WaitGroup
		for range 8 {
			callers.Go(func() {
				for range 5 {
					result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "append", Arguments: appendArgs{Line: "x"}})
					if !assert.NoError(t, err) {
						return
					}
					if !result.IsError {
						ran.Add(1)
						continue
					}
					denied.Add(1)
					text, _ := json.Marshal(result.Content)
					assert.Contains(t, string(text), "This call did not run")
				}
			})
		}
		callers.Wait()
		assert.EqualValues(t, 40, ran.Load()+denied.Load())
		assert.Positive(t, ran.Load())
		assert.Equal(t, ran.Load(), f.writes.Load()-before, version)
	}
}

// The answer of a write reaches the front, and the stream of its client is dead: the client
// left, and the front did not see it before. The answer is lost, and the next equal call of
// the session gets the recorded result. The write does not run again.
func TestMCPFrontLostAnswer(t *testing.T) {
	f := newFrontFixture(t)
	c := &rawClient{t: t, url: f.url + "/mcp/toy"}
	c.initialize()

	req := httptest.NewRequest(http.MethodPost, "/mcp/toy", strings.NewReader(holdCall(2)))
	c.setHeaders(req)
	dead := &deadStream{header: http.Header{}}
	served := make(chan struct{})
	go func() {
		defer close(served)
		f.router.ServeHTTP(dead, req)
	}()
	waitFor(t, f.holding)
	f.releaseHold()
	waitFor(t, served)
	require.Equal(t, http.StatusOK, dead.status, "the stream started")

	resp, err := c.post(t.Context(), holdCall(3))
	require.NoError(t, err)
	answer := c.answer(resp)
	assert.Contains(t, answer, `"id":3`)
	assert.Contains(t, answer, "held x")
	assert.EqualValues(t, 1, f.writes.Load(), "the write runs once")
}

// The recorded result of an earlier pass goes to a client stream that blocks and then fails:
// the network of the client dropped. The client makes the equal call again on a new
// connection while the write blocks. That call waits until the front knows that the result
// is lost, and then gets it. The write does not run again.
func TestMCPFrontLostReplay(t *testing.T) {
	f := newFrontFixture(t)
	const path = "/mcp/r/ticket-8/toy"
	first := &rawClient{t: t, url: f.url + path}
	first.initialize()
	resp, err := first.post(t.Context(), appendCall(2))
	require.NoError(t, err)
	require.Contains(t, first.answer(resp), "appended x")

	again := &rawClient{t: t, url: f.url + path}
	again.initialize() // the agent started again: its first session ends
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(appendCall(2)))
	again.setHeaders(req)
	stuck := &stuckStream{header: http.Header{}, writing: make(chan struct{}), fail: make(chan struct{})}
	served := make(chan struct{})
	go func() {
		defer close(served)
		f.router.ServeHTTP(stuck, req)
	}()
	waitFor(t, stuck.writing)

	// The retry has its answer when the body ends; the headers come at once.
	retried := make(chan *http.Response, 1)
	go func() {
		resp, err := again.post(t.Context(), appendCall(3))
		if assert.NoError(t, err) {
			body, err := io.ReadAll(resp.Body)
			assert.NoError(t, err)
			_ = resp.Body.Close()
			resp.Body = io.NopCloser(bytes.NewReader(body))
		}
		retried <- resp
	}()
	select {
	case <-retried:
		require.FailNow(t, "the equal call did not wait for the result that the client did not get")
	case <-time.After(200 * time.Millisecond):
	}
	close(stuck.fail)
	waitFor(t, served)
	select {
	case resp = <-retried:
	case <-time.After(frontTimeout):
		require.FailNow(t, "timed out")
	}
	require.NotNil(t, resp)
	answer := again.answer(resp)
	assert.Contains(t, answer, `"id":3`)
	assert.Contains(t, answer, "appended x")
	assert.EqualValues(t, 1, f.writes.Load(), "the write runs once")
}

// stuckStream is the response of a client whose network dropped: a write of the body blocks
// until fail is closed, and then fails.
type stuckStream struct {
	header  http.Header
	writing chan struct{}
	fail    chan struct{}
	once    sync.Once
}

func (d *stuckStream) Header() http.Header { return d.header }

func (*stuckStream) WriteHeader(int) {}

func (d *stuckStream) Write([]byte) (int, error) {
	d.once.Do(func() { close(d.writing) })
	<-d.fail
	return 0, errors.New("the client is gone")
}

// deadStream is the response of a client that is gone: the status goes, and no byte of the
// body does.
type deadStream struct {
	header http.Header
	status int
}

func (d *deadStream) Header() http.Header { return d.header }

func (d *deadStream) WriteHeader(status int) { d.status = status }

func (*deadStream) Write([]byte) (int, error) { return 0, errors.New("the client is gone") }

// An agent before 2026-07-28 that dies without DELETE and starts again on the same run key
// opens a new session. The front ends the sessions of its earlier life, so the new one gets
// the outcomes of the calls that the earlier one made: of a call that it got the answer of,
// and of one whose answer it did not get. No write runs twice.
func TestMCPFrontAgentStartsAgain(t *testing.T) {
	f := newFrontFixture(t)
	path := f.url + "/mcp/r/ticket-9/sessions-toy"
	first := &rawClient{t: t, url: path}
	first.initialize()
	resp, err := first.post(t.Context(), appendCall(2))
	require.NoError(t, err)
	assert.Contains(t, first.answer(resp), "appended x")

	ctx, cancel := context.WithCancel(t.Context())
	left := make(chan struct{})
	go func() {
		defer close(left)
		if resp, err := first.post(ctx, holdCall(3)); err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}()
	waitFor(t, f.holding)
	cancel() // the agent dies
	<-left
	f.releaseHold()
	require.Eventually(t, func() bool { return f.writes.Load() == 2 }, frontTimeout, time.Millisecond)
	f.requireNoRunningStep(t)

	second := &rawClient{t: t, url: path}
	second.initialize()
	for i, call := range []struct{ body, result string }{{appendCall(4), "appended x"}, {holdCall(5), "held x"}} {
		resp, err := second.post(t.Context(), call.body)
		require.NoError(t, err)
		assert.Contains(t, second.answer(resp), call.result, "call %d", i)
	}
	assert.EqualValues(t, 2, f.writes.Load(), "no write runs twice")
	runs := f.runs(t)
	require.Len(t, runs, 1)
	assert.Len(t, runs[0].Steps, 2)
}

func holdCall(id int) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"hold","arguments":{"line":"x"}}}`, id)
}

func appendCall(id int) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"append","arguments":{"line":"x"}}}`, id)
}

// requireStep waits until the journal has a step with the status.
func (f *frontFixture) requireStep(t *testing.T, status StepStatus) {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, run := range f.runs(t) {
			for _, step := range run.Steps {
				if step.Status == status {
					return true
				}
			}
		}
		return false
	}, frontTimeout, 10*time.Millisecond)
}

// requireNoRunningStep waits until no step of the journal is running.
func (f *frontFixture) requireNoRunningStep(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, run := range f.runs(t) {
			for _, step := range run.Steps {
				if step.Status == StepStatusRunning {
					return false
				}
			}
		}
		return true
	}, frontTimeout, 20*time.Millisecond)
}

func waitFor[T any](t *testing.T, c <-chan T) (got T) {
	t.Helper()
	select {
	case got = <-c:
	case <-time.After(frontTimeout):
		require.FailNow(t, "timed out")
	}
	return got
}

// rawClient speaks MCP 2025-11-25 over HTTP by hand, for what the SDK client does not do.
type rawClient struct {
	t       *testing.T
	url     string
	session string
}

func (c *rawClient) post(ctx context.Context, body string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, strings.NewReader(body))
	require.NoError(c.t, err)
	c.setHeaders(req)
	return http.DefaultClient.Do(req)
}

func (c *rawClient) setHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
		req.Header.Set("MCP-Protocol-Version", sessionVersion)
	}
}

// answer returns the data of the last event of a response, or its JSON body.
func (c *rawClient) answer(resp *http.Response) string {
	c.t.Helper()
	defer func() { _ = resp.Body.Close() }()
	var body bytes.Buffer
	_, err := body.ReadFrom(resp.Body)
	require.NoError(c.t, err)
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		return body.String()
	}
	var last string
	for line := range strings.SplitSeq(body.String(), "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			last = data
		}
	}
	return last
}

func (c *rawClient) initialize() {
	c.t.Helper()
	resp, err := c.post(c.t.Context(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+sessionVersion+
		`","capabilities":{},"clientInfo":{"name":"raw","version":"1"}}}`)
	require.NoError(c.t, err)
	c.session = resp.Header.Get("Mcp-Session-Id")
	require.NotEmpty(c.t, c.session)
	var answer struct {
		Result json.RawMessage `json:"result"`
	}
	require.NoError(c.t, json.Unmarshal([]byte(c.answer(resp)), &answer))
	require.NotNil(c.t, answer.Result)
	resp, err = c.post(c.t.Context(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	require.NoError(c.t, err)
	_ = resp.Body.Close()
	require.Equal(c.t, http.StatusAccepted, resp.StatusCode)
}

// The front answers what it does not serve with an HTTP status and a JSON-RPC error.
func TestMCPFrontRefusals(t *testing.T) {
	f := newFrontFixture(t)
	const (
		meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`
		bare = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}`
	)
	toolCall := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"append","arguments":{"line":"x"},` + meta + `}}`
	sessionless := map[string]string{"MCP-Protocol-Version": sessionlessVersion, "Mcp-Method": "tools/call", "Mcp-Name": "append"}
	for _, tc := range []struct {
		name, method, path, body string
		header                   map[string]string
		status, code             int
	}{
		{"a GET without a session", http.MethodGet, "/mcp/toy", "", nil, http.StatusMethodNotAllowed, -32600},
		{"a DELETE without a session", http.MethodDelete, "/mcp/toy", "", nil, http.StatusMethodNotAllowed, -32600},
		{"PUT", http.MethodPut, "/mcp/toy", "", nil, http.StatusMethodNotAllowed, -32600},
		{"an ended session", http.MethodPost, "/mcp/toy", `{"jsonrpc":"2.0","id":1,"method":"ping"}`,
			map[string]string{"Mcp-Session-Id": "gone"}, http.StatusNotFound, -32600},
		{"a GET of an ended session", http.MethodGet, "/mcp/toy", "", map[string]string{"Mcp-Session-Id": "gone"},
			http.StatusNotFound, -32600},
		{"no session and no metadata", http.MethodPost, "/mcp/toy", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil,
			http.StatusBadRequest, -32600},
		{"a batch", http.MethodPost, "/mcp/toy", `[` + toolCall + `]`, sessionless, http.StatusBadRequest, -32600},
		{"not JSON", http.MethodPost, "/mcp/toy", `{`, nil, http.StatusBadRequest, -32700},
		{"another Mcp-Name", http.MethodPost, "/mcp/toy", toolCall,
			map[string]string{"MCP-Protocol-Version": sessionlessVersion, "Mcp-Method": "tools/call", "Mcp-Name": "hold"},
			http.StatusBadRequest, -32020},
		{"no Mcp-Method", http.MethodPost, "/mcp/toy", toolCall, map[string]string{"MCP-Protocol-Version": sessionlessVersion},
			http.StatusBadRequest, -32020},
		{"an unknown server", http.MethodPost, "/mcp/nothing", toolCall, sessionless, http.StatusNotFound, -32603},
		{"no clientCapabilities", http.MethodPost, "/mcp/toy",
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"append",` + bare + `}}`, sessionless,
			http.StatusBadRequest, -32602},
		{"a version without sessions in a session", http.MethodPost, "/mcp/toy", `{"jsonrpc":"2.0","id":1,"method":"ping"}`,
			map[string]string{"Mcp-Session-Id": "gone", "MCP-Protocol-Version": "1999-01-01"}, http.StatusBadRequest, -32600},
		{"a notification of 2026-07-28", http.MethodPost, "/mcp/toy", `{"jsonrpc":"2.0","method":"notifications/roots/list_changed"}`,
			map[string]string{"MCP-Protocol-Version": sessionlessVersion, "Mcp-Method": "notifications/roots/list_changed"},
			http.StatusAccepted, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), tc.method, f.url+tc.path, strings.NewReader(tc.body))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			for name, value := range tc.header {
				req.Header.Set(name, value)
			}
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			assert.Equal(t, tc.status, resp.StatusCode)
			if tc.code == 0 {
				return
			}
			var answer struct {
				Error struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&answer))
			assert.Equal(t, tc.code, answer.Error.Code, answer.Error.Message)
		})
	}
	assert.Zero(t, f.writes.Load())

	// A request of 2026-07-28 ignores an Mcp-Session-Id.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, f.url+"/mcp/toy", strings.NewReader(toolCall))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Session-Id", "gone")
	for name, value := range sessionless {
		req.Header.Set(name, value)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, string(body), "appended x")

	// A path under /mcp that the front does not have is a JSON 404 of the API, not the console.
	rec := call(f.router, http.MethodGet, "/mcp/r/key", "")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "application/json")
}
