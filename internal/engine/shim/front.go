package shim

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
)

const (
	// frontIdle is how long a session of the front lives without a request or a stream.
	frontIdle = 10 * time.Minute
	// keepAlive is the time between the comment lines of a quiet event stream.
	keepAlive = 15 * time.Second
	// writeWait is how long one write to a client can take. A client that reads nothing for
	// that long is gone, so the answer is lost, and the next equal call need not wait for TCP.
	writeWait = 30 * time.Second
	// sessionHeader names the session of a client before 2026-07-28.
	sessionHeader = "Mcp-Session-Id"
	// codeHeaderMismatch is the JSON-RPC error of a request whose headers do not match its
	// body (2026-07-28).
	codeHeaderMismatch = -32020
	// sessionlessVersion is the first version of MCP without sessions.
	sessionlessVersion = "2026-07-28"
)

// sessionVersions are the versions of MCP with sessions, for the MCP-Protocol-Version header
// of a request in a session.
var sessionVersions = []string{"2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25"}

// Upstream is an MCP server that the front reaches.
type Upstream struct {
	URL    string
	Header http.Header
}

// Route is what the path of a request to the front names.
type Route struct {
	// Project is the name of the project of the runs.
	Project string
	// Server is the name of the upstream.
	Server string
	// RunKey names the run of each call, or is "".
	RunKey string
}

// FrontOptions are what the front needs of the server that it is a part of.
type FrontOptions struct {
	// API answers the requests of the front to continua.
	API http.Handler
	// Upstream returns the upstream with this name. found is false when there is none.
	Upstream func(name string) (upstream *Upstream, found bool, err error)
}

// Front is the Streamable HTTP front of engine v2 (#585): POST, GET and DELETE on
// /mcp/{server} and /mcp/r/{run_key}/{server}. It is the shim of `continua mcp wrap --url`
// in the server: the client of an agent speaks MCP over HTTP to it, and it journals each
// tools/call over the call protocol before the call goes to the upstream. So the calls
// have the guarantees of the shim.
//
// A session of the front is one shim: one executor and one pass of the agent.
//
//   - A client up to 2025-11-25 opens a session with initialize, and the front gives it an
//     Mcp-Session-Id of its own. The session of the upstream is a different one, which the
//     front renews when the upstream ends it. DELETE ends the session, and so does the
//     front after frontIdle without a request or an open stream. Then the client gets 404
//     and initializes again. On a route with a run key, an initialize of a client (the same
//     address and clientInfo) ends its earlier sessions first (restart).
//   - A request of 2026-07-28 has no session, and ignores an Mcp-Session-Id. The requests
//     of one client to one route share a session: the same address and the same
//     clientInfo. The session ends after frontIdle without a request, and the next request
//     has a new one. So an agent that starts again sooner is the same pass, and an equal
//     call that its earlier process got the answer of runs again: the front cannot tell.
//
// Each call finds its run by the resolve order of /v1/calls:resolve: the trace context of
// the call, the run key of the path (rule 5), then the session (rule 6). So without a run
// key, each session starts a new run, and a run ends 10 minutes after its last call.
//
// What the front does not do: it resumes no stream (no event has an id, and Last-Event-ID
// does nothing), passes no JSON-RPC batch, and sends no header of the client upstream: the
// registration has the headers of the upstream. When the client closes the stream of a
// request, the front cancels the request, also before 2026-07-28: it cannot give the answer
// on another stream. The result of a call still goes to continua, which gives it to the next
// equal call of the pass.
type Front struct {
	opts      FrontOptions
	transport http.RoundTripper
	cwd       string
	// ctx ends when the front closes, and killed shortly after that. Each session that ends
	// has less time then.
	ctx, killed        context.Context
	cancel, cancelKill context.CancelFunc
	// ending counts the sessions that end, and the reaper.
	ending sync.WaitGroup

	mu sync.Mutex
	// sessions are the sessions by Mcp-Session-Id, and shared those of 2026-07-28.
	sessions map[string]*frontSession
	shared   map[sharedKey]*frontSession
	closed   bool
	// idle is frontIdle, shorter in tests.
	idle time.Duration
}

// sharedKey is one client of 2026-07-28 on one route: its address and its clientInfo.
type sharedKey struct {
	route                       Route
	host, client, clientVersion string
}

// NewFront returns the front. It starts no session before the first request.
func NewFront(opts FrontOptions) *Front {
	cwd, _ := os.Getwd() // only for people to read
	f := &Front{
		opts: opts, transport: handlerTransport{opts.API}, cwd: cwd,
		sessions: map[string]*frontSession{}, shared: map[sharedKey]*frontSession{}, idle: frontIdle,
	}
	f.ctx, f.cancel = context.WithCancel(context.Background())
	f.killed, f.cancelKill = context.WithCancel(context.Background())
	f.ending.Go(f.reap)
	return f
}

// Close ends every session, quickly: the calls in flight have up to 3 seconds for their
// results. Call it before the engine stops, which records the ends.
func (f *Front) Close() {
	f.mu.Lock()
	f.closed = true
	sessions := make([]*frontSession, 0, len(f.sessions)+len(f.shared))
	for _, s := range f.sessions {
		sessions = append(sessions, s)
	}
	for _, s := range f.shared {
		sessions = append(sessions, s)
	}
	clear(f.sessions)
	clear(f.shared)
	f.mu.Unlock()
	f.cancel()
	kill := time.AfterFunc(3*time.Second, f.cancelKill)
	defer kill.Stop()
	for _, s := range sessions {
		f.end(s)
	}
	f.ending.Wait()
	f.cancelKill()
}

// reap ends the sessions without a request for idle.
func (f *Front) reap() {
	ticker := time.NewTicker(min(f.idle/4, time.Minute))
	defer ticker.Stop()
	for {
		select {
		case <-f.ctx.Done():
			return
		case <-ticker.C:
		}
		f.mu.Lock()
		var idle []*frontSession
		for id, s := range f.sessions {
			if s.idleFor(f.idle) {
				delete(f.sessions, id)
				idle = append(idle, s)
			}
		}
		for key, s := range f.shared {
			if s.idleFor(f.idle) {
				delete(f.shared, key)
				idle = append(idle, s)
			}
		}
		f.mu.Unlock()
		for _, s := range idle {
			f.end(s)
		}
	}
}

// end ends a session in the background. The caller removed it from the maps, and holds the
// lock or is counted in ending, so that Close waits for the end.
func (f *Front) end(s *frontSession) {
	f.ending.Go(func() {
		s.shim.detach()
		s.shim.drain(&ending{signalled: f.ctx, killed: f.killed})
		s.shim.log.close()
	})
}

// frontSession is one shim of the front.
type frontSession struct {
	id    string
	route Route
	// agent is the client that opened a session before 2026-07-28.
	agent sharedKey
	shim  *shim
	conn  *frontConn

	mu sync.Mutex
	// active counts the requests and streams that are open, and used is the end of the last.
	active int
	used   time.Time
}

func (s *frontSession) enter() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active++
}

func (s *frontSession) exit() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active--
	s.used = time.Now()
}

func (s *frontSession) idleFor(idle time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active == 0 && time.Since(s.used) > idle
}

// errNoUpstream is the error of a route whose server is not registered.
var errNoUpstream = errors.New("no MCP server has this name")

// open starts a session on the route. The caller adds it to a map.
func (f *Front) open(ctx context.Context, route Route) (*frontSession, error) {
	upstream, found, err := f.opts.Upstream(route.Server)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errNoUpstream
	}
	cfg := &Config{
		Server: route.Server, URL: upstream.URL, Header: upstream.Header,
		Continua: Continua{Endpoint: "http://localhost", Project: route.Project, Transport: f.transport},
	}
	if route.RunKey != "" {
		run, err := f.keyedRun(ctx, cfg, route.RunKey)
		if err != nil {
			return nil, err
		}
		cfg.RunID = &run
	}
	executor := &contract.ExecutorRegisterRequest{
		ExecutorId: uuid.NewString(), Kind: contract.ExecutorKindShim, Server: &cfg.Server, Cwd: f.cwd,
		PidChain: []contract.ProcessIdentity{}, RunId: cfg.RunID,
	}
	if err := describeUpstream(executor, cfg); err != nil {
		return nil, err
	}
	s := newShim(cfg, newLogger(frontLog{}, "MCP front: "), executor, uuid.NewString())
	s.upstream = newRemote(s, cfg.URL, cfg.Header)
	conn := newFrontConn()
	s.agent = conn
	s.startLink()
	return &frontSession{route: route, shim: s, conn: conn, used: time.Now()}, nil
}

// keyedRun returns the run of the run key of the route: the run that has the key as its
// name and its key.
func (f *Front) keyedRun(ctx context.Context, cfg *Config, runKey string) (uuid.UUID, error) {
	var run contract.Run
	err := newClient(&cfg.Continua).do(ctx, http.MethodPost, "/v1/runs",
		&contract.CreateRunRequest{Origin: contract.RunOriginGateway, Name: runKey, RunKey: &runKey}, &run)
	if err != nil {
		return uuid.Nil, fmt.Errorf("open the run of the key %q: %w", runKey, err)
	}
	return run.Id, nil
}

// frontLog writes the lines of the shim's logger to the log of the server.
type frontLog struct{}

func (frontLog) Write(p []byte) (int, error) {
	slog.Warn(strings.TrimSpace(string(p)))
	return len(p), nil
}

// Serve answers one request on the route.
func (f *Front) Serve(w http.ResponseWriter, r *http.Request, route Route) {
	switch r.Method {
	case http.MethodPost:
		f.post(w, r, route)
	case http.MethodGet:
		f.get(w, r, route)
	case http.MethodDelete:
		f.delete(w, r, route)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		writeRPCError(w, http.StatusMethodNotAllowed, nil, codeInvalidRequest, "The MCP endpoint takes POST, GET and DELETE.")
	}
}

// post handles one message of a client.
func (f *Front) post(w http.ResponseWriter, r *http.Request, route Route) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	if err != nil {
		writeRPCError(w, http.StatusRequestEntityTooLarge, nil, codeInvalidRequest, "The message is over 64 MiB, or did not arrive.")
		return
	}
	body = bytes.TrimSpace(body)
	switch {
	case !json.Valid(body):
		writeRPCError(w, http.StatusBadRequest, nil, codeParseError, "The body is not valid JSON.")
		return
	case body[0] == '[':
		writeRPCError(w, http.StatusBadRequest, nil, codeInvalidRequest,
			"Continua does not pass JSON-RPC batches. Send each message on its own.")
		return
	}
	m := parseMessage(append(body, '\n'))
	if !m.jsonrpc || m.method == "" && m.id == nil {
		writeRPCError(w, http.StatusBadRequest, m.id, codeInvalidRequest, "The body is not a JSON-RPC message.")
		return
	}
	s, created, ok := f.session(w, r, route, &m)
	if !ok {
		return
	}
	s.enter()
	defer s.exit()
	switch {
	case m.isRequest():
		f.exchange(w, r, s, &m, created)
		return
	case m.method == methodCancelled:
		// The client knows the request by its own id.
		var params map[string]json.RawMessage
		_ = json.Unmarshal(m.params, &params)
		id, known := s.conn.frontID(params["requestId"])
		if !known {
			break // it has its answer
		}
		params["requestId"] = id
		encoded, _ := json.Marshal(params) // the values are JSON that a decoder read
		s.shim.fromAgent(encodeFields(map[string]json.RawMessage{
			"jsonrpc": json.RawMessage(`"2.0"`), "method": json.RawMessage(`"` + methodCancelled + `"`), "params": encoded,
		}))
	default:
		s.shim.fromAgent(m.line)
	}
	w.WriteHeader(http.StatusAccepted)
}

// session returns the session of a message, or answers the request with an error. created
// is true for a session that the message opened.
func (f *Front) session(w http.ResponseWriter, r *http.Request, route Route, m *message) (s *frontSession, created, ok bool) {
	id := r.Header.Get(sessionHeader)
	meta := m.meta()
	// A request of 2026-07-28 has no session: it ignores an Mcp-Session-Id.
	sessionless := meta.ProtocolVersion >= sessionlessVersion
	switch {
	case m.method == methodInitialize:
		var params struct {
			ClientInfo *contract.ClientInfo `json:"clientInfo"`
		}
		_ = json.Unmarshal(m.params, &params)
		agent := agentKey(route, r, params.ClientInfo)
		if route.RunKey != "" {
			f.restart(&agent)
		}
		s, ok = f.start(w, r, route, m, func(s *frontSession) *frontSession {
			s.id, s.agent = uuid.NewString(), agent
			f.sessions[s.id] = s
			return s
		})
		return s, ok, ok
	case id != "" && !sessionless:
		s = f.byID(w, r, route, m.id)
		return s, false, s != nil
	case meta.ProtocolVersion == "" && !m.isRequest() && r.Header.Get("MCP-Protocol-Version") >= sessionlessVersion:
		w.WriteHeader(http.StatusAccepted) // a notification of 2026-07-28 belongs to no session
		return nil, false, false
	case meta.ProtocolVersion == "":
		writeRPCError(w, http.StatusBadRequest, m.id, codeInvalidRequest,
			"The request has no Mcp-Session-Id. Send initialize first, or the request metadata of MCP 2026-07-28.")
		return nil, false, false
	}
	if problem := headerMismatch(r.Header, m, meta.ProtocolVersion); problem != "" {
		writeRPCError(w, http.StatusBadRequest, m.id, codeHeaderMismatch, "Header mismatch: "+problem)
		return nil, false, false
	}
	if m.isRequest() && meta.Capabilities == nil {
		writeRPCError(w, http.StatusBadRequest, m.id, codeInvalidParams,
			"The request has no _meta field io.modelcontextprotocol/clientCapabilities.")
		return nil, false, false
	}
	if lacksTasks(m, &meta) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write(missingTasks(m.id))
		return nil, false, false
	}
	key := agentKey(route, r, meta.ClientInfo)
	f.mu.Lock()
	s = f.shared[key]
	f.mu.Unlock()
	if s != nil {
		return s, false, true
	}
	s, ok = f.start(w, r, route, m, func(started *frontSession) *frontSession {
		if other := f.shared[key]; other != nil { // another request started one at the same time
			return other
		}
		f.shared[key] = started
		return started
	})
	return s, false, ok
}

// agentKey names a client on a route: its address and its clientInfo.
func agentKey(route Route, r *http.Request, info *contract.ClientInfo) sharedKey {
	key := sharedKey{route: route, host: clientHost(r)}
	if info != nil {
		key.client = info.Name
		if info.Version != nil {
			key.clientVersion = *info.Version
		}
	}
	return key
}

// restart ends the sessions of an agent that initializes again on a route with a run key, as
// DELETE does. A client that opens a new session there is the agent that started again: its
// earlier sessions would live on until they are idle, and their executors with them, so the
// new pass would run again the calls that the earlier one made (#585). After the end, those
// calls are of an agent that is gone, and the new pass gets their outcomes.
func (f *Front) restart(agent *sharedKey) {
	f.mu.Lock()
	var ended []*frontSession
	for id, s := range f.sessions {
		if s.agent == *agent {
			delete(f.sessions, id)
			ended = append(ended, s)
		}
	}
	for _, s := range ended {
		f.end(s)
	}
	f.mu.Unlock()
}

// start opens a session. add puts it in a map, or returns the session to use in its place.
// When the front closed, or add returns another session, the new one ends at once.
func (f *Front) start(
	w http.ResponseWriter, r *http.Request, route Route, m *message, add func(*frontSession) *frontSession,
) (s *frontSession, ok bool) {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		refuseClosed(w, m)
		return nil, false
	}
	f.ending.Add(1) // Close waits for this start
	f.mu.Unlock()
	defer f.ending.Done()
	// The open can wait for the engine, which stops only after the front.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(f.ctx, cancel)()
	started, err := f.open(ctx, route)
	if err != nil {
		status, text := http.StatusServiceUnavailable, "Continua cannot open the MCP session: "+err.Error()
		if errors.Is(err, errNoUpstream) {
			status = http.StatusNotFound
			text = fmt.Sprintf("Continua has no MCP server named %q. Add it with `continua mcp add %s --url <url>`.",
				route.Server, route.Server)
		}
		writeRPCError(w, status, m.id, codeInternalError, text)
		return nil, false
	}
	f.mu.Lock()
	closed := f.closed
	if !closed {
		s = add(started)
	}
	if s != started {
		f.end(started)
	}
	f.mu.Unlock()
	if closed {
		refuseClosed(w, m)
		return nil, false
	}
	return s, true
}

// refuseClosed answers a request that came while the front closes.
func refuseClosed(w http.ResponseWriter, m *message) {
	writeRPCError(w, http.StatusServiceUnavailable, m.id, codeInternalError, "Continua is stopping.")
}

// headerMismatch checks the headers that 2026-07-28 repeats from the body of a request. The
// front sends the request on with headers from its body, so it reads no other header.
func headerMismatch(header http.Header, m *message, version string) string {
	if got := header.Get("MCP-Protocol-Version"); got != version {
		return fmt.Sprintf("MCP-Protocol-Version is %q, and the body has %q", got, version)
	}
	if got := header.Get("Mcp-Method"); got != m.method {
		return fmt.Sprintf("Mcp-Method is %q, and the body has %q", got, m.method)
	}
	var field string
	switch m.method {
	case methodToolsCall, "prompts/get":
		field = "name"
	case "resources/read":
		field = "uri"
	case methodTasksGet, methodTasksUpdate, methodTasksCancel:
		if header.Get("Mcp-Name") == "" {
			return "" // only the extension asks for it
		}
		field = "taskId"
	default:
		return ""
	}
	var want string
	_ = json.Unmarshal(m.fields()[field], &want)
	got := header.Get("Mcp-Name")
	if encoded, ok := strings.CutPrefix(got, "=?base64?"); ok && strings.HasSuffix(encoded, "?=") {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(encoded, "?="))
		if err != nil {
			return "Mcp-Name is not valid Base64"
		}
		got = string(decoded)
	}
	if got != want {
		return fmt.Sprintf("Mcp-Name does not match params.%s", field)
	}
	return ""
}

// clientHost is the address of the client, without its port.
func clientHost(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// exchange passes a request of the client to the shim, and answers with what comes back
// for it. When the client leaves first, the front cancels the request.
func (f *Front) exchange(w http.ResponseWriter, r *http.Request, s *frontSession, m *message, created bool) {
	ex, id, ok := s.conn.begin(m.id)
	if !ok {
		writeRPCError(w, http.StatusNotFound, m.id, codeInvalidRequest, "The MCP session ended. Initialize a new one.")
		return
	}
	if created {
		w.Header().Set(sessionHeader, s.id)
	}
	// An exchange that did not leave gave its client the answer, if it had one.
	defer s.conn.ended(ex, false)
	s.shim.fromAgent(withID(m.line, m.id, id))
	// A tool call can last longer than the write timeout of the server.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	sse := acceptsEvents(r)
	if sse {
		startEvents(w)
	}
	var answer []byte
	err := f.follow(r.Context(), s.conn, ex.stream, func(line []byte) error {
		if sse {
			return writeEvent(w, line)
		}
		if got := parseMessage(line); got.isResponse() {
			answer = line
		}
		return nil
	}, sse, w)
	switch {
	case err != nil && created:
		// Nobody has the id of the session.
		s.conn.leave(ex)
		f.drop(s)
	case err != nil:
		// The answer, when it came, is lost: the shim tells continua.
		s.conn.leave(ex)
		s.shim.fromAgent(cancelLine(id))
	case sse:
		if r.Context().Err() != nil {
			s.conn.leave(ex) // when unsure, the client did not get it
		}
	case answer != nil:
		w.Header().Set("Content-Type", "application/json")
		writeBefore(w)
		if _, err := w.Write(answer); err != nil || r.Context().Err() != nil {
			s.conn.leave(ex)
		}
	default:
		writeRPCError(w, http.StatusNotFound, m.id, codeInternalError, "The MCP session ended before the answer.")
	}
}

// drop ends a session that a client has.
func (f *Front) drop(s *frontSession) {
	f.mu.Lock()
	removed := f.sessions[s.id] == s
	delete(f.sessions, s.id)
	if removed {
		f.end(s)
	}
	f.mu.Unlock()
}

// cancelLine cancels the request with the id in the shim.
func cancelLine(id json.RawMessage) []byte {
	return []byte(`{"jsonrpc":"2.0","method":"` + methodCancelled + `","params":{"requestId":` + string(id) +
		`,"reason":"The client closed the request."}}` + "\n")
}

// follow passes the lines of a stream to send until it ends. It returns an error when the
// client leaves first. An event stream gets a comment line when it is quiet.
func (f *Front) follow(
	ctx context.Context, conn *frontConn, st *stream, send func([]byte) error, events bool, w http.ResponseWriter,
) error {
	quiet := time.NewTicker(keepAlive)
	defer quiet.Stop()
	for {
		lines, done := conn.take(st)
		if len(lines) > 0 && ctx.Err() != nil {
			return ctx.Err() // a line written now would count as read
		}
		for _, line := range lines {
			if err := send(line); err != nil {
				return err
			}
		}
		if done {
			return nil
		}
		select {
		case <-st.wake:
		case <-ctx.Done():
			return ctx.Err()
		case <-quiet.C:
			if !events {
				continue
			}
			if err := writeComment(w); err != nil {
				return err
			}
		}
	}
}

// get opens the stream of a session before 2026-07-28, for the messages of the upstream
// that belong to no request.
func (f *Front) get(w http.ResponseWriter, r *http.Request, route Route) {
	s := f.byID(w, r, route, nil)
	if s == nil {
		return
	}
	st, ok := s.conn.listen()
	if !ok {
		writeRPCError(w, http.StatusNotFound, nil, codeInvalidRequest, "The MCP session ended. Initialize a new one.")
		return
	}
	s.enter()
	defer s.exit()
	defer s.conn.stopListening(st)
	startEvents(w)
	_ = f.follow(r.Context(), s.conn, st, func(line []byte) error { return writeEvent(w, line) }, true, w)
}

// delete ends a session before 2026-07-28.
func (f *Front) delete(w http.ResponseWriter, r *http.Request, route Route) {
	s := f.byID(w, r, route, nil)
	if s == nil {
		return
	}
	f.drop(s)
	w.WriteHeader(http.StatusNoContent)
}

// byID returns the session that the request names, or answers it: 405 for a request
// without a session, which 2026-07-28 has no GET or DELETE for, and 400 for a version of MCP
// that has no sessions. messageID is the id of the request in the body, or nil.
func (f *Front) byID(w http.ResponseWriter, r *http.Request, route Route, messageID json.RawMessage) *frontSession {
	id := r.Header.Get(sessionHeader)
	if id == "" {
		w.Header().Set("Allow", "POST")
		writeRPCError(w, http.StatusMethodNotAllowed, messageID, codeInvalidRequest,
			"GET and DELETE need the Mcp-Session-Id of a session that initialize opened.")
		return nil
	}
	if version := r.Header.Get("MCP-Protocol-Version"); version != "" && !slices.Contains(sessionVersions, version) {
		writeRPCError(w, http.StatusBadRequest, messageID, codeInvalidRequest,
			fmt.Sprintf("MCP-Protocol-Version %q is not a version of MCP with sessions.", version))
		return nil
	}
	f.mu.Lock()
	s := f.sessions[id]
	f.mu.Unlock()
	if s == nil || s.route != route {
		writeRPCError(w, http.StatusNotFound, messageID, codeInvalidRequest,
			"The MCP session ended, or this endpoint does not have it. Initialize a new one.")
		return nil
	}
	return s
}

// acceptsEvents reports whether the client takes an event stream.
func acceptsEvents(r *http.Request) bool {
	for _, accepted := range strings.Split(strings.Join(r.Header.Values("Accept"), ","), ",") {
		if mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(accepted)); err == nil &&
			(mediaType == "text/event-stream" || mediaType == "*/*" || mediaType == "text/*") {
			return true
		}
	}
	return false
}

// startEvents starts an event stream. It can last longer than the write timeout of the
// server.
func startEvents(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_ = http.NewResponseController(w).Flush()
}

// writeEvent sends one message as an event. A message is one line.
func writeEvent(w http.ResponseWriter, line []byte) error {
	writeBefore(w)
	if _, err := fmt.Fprintf(w, "event: message\ndata: %s\n\n", bytes.TrimRight(line, "\r\n")); err != nil {
		return err
	}
	return http.NewResponseController(w).Flush()
}

func writeComment(w http.ResponseWriter) error {
	writeBefore(w)
	if _, err := io.WriteString(w, ":\n\n"); err != nil {
		return err
	}
	return http.NewResponseController(w).Flush()
}

// writeBefore gives the next write to the client writeWait. Between writes, as while a tool
// call runs, the client has no deadline: the deadline is only checked during a write.
func writeBefore(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(writeWait))
}

// writeRPCError answers with a status and a JSON-RPC error. A nil id is null.
func writeRPCError(w http.ResponseWriter, status int, id json.RawMessage, code int, text string) {
	if id == nil {
		id = json.RawMessage("null")
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(errorLine(id, code, text))
}
