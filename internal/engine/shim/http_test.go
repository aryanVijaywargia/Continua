package shim

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	initializeLine = `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},` +
		`"clientInfo":{"name":"agent","version":"1"}}}`
	initializedLine  = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	initializeResult = `{"protocolVersion":"2025-11-25","capabilities":{},"serverInfo":{"name":"toy","version":"1"}}`
)

// sessionServer is an MCP server of 2025-11-25 with sessions. It keeps each request that
// is not a POST.
type sessionServer struct {
	*mcpServer
	mu sync.Mutex
	// session is the current session, and sessions counts them.
	session  string
	sessions int
	others   []*http.Request
}

// newSessionServer answers a request in a session with answer, and a GET with get.
func newSessionServer(
	t *testing.T, answer func(w http.ResponseWriter, r *http.Request, m *message), get http.HandlerFunc,
) *sessionServer {
	t.Helper()
	s := &sessionServer{}
	s.mcpServer = newMCPServer(t, func(w http.ResponseWriter, r *http.Request, m *message) {
		s.mu.Lock()
		if m.method == methodInitialize {
			s.sessions++
			s.session = fmt.Sprintf("session-%d", s.sessions)
			w.Header().Set("Mcp-Session-Id", s.session)
		}
		current := m.method == methodInitialize || r.Header.Get("Mcp-Session-Id") == s.session
		s.mu.Unlock()
		switch {
		case !current:
			http.Error(w, "no such session", http.StatusNotFound)
		case m.method == methodInitialize:
			answerJSON(w, m, initializeResult)
		default:
			answer(w, r, m)
		}
	}, func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.others = append(s.others, r)
		current := r.Header.Get("Mcp-Session-Id") == s.session
		s.mu.Unlock()
		switch {
		case !current:
			http.Error(w, "no such session", http.StatusNotFound)
		case r.Method == http.MethodGet:
			get(w, r)
		}
	})
	return s
}

func (s *sessionServer) sent(method string) []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	var sent []*http.Request
	for _, r := range s.others {
		if r.Method == method {
			sent = append(sent, r)
		}
	}
	return sent
}

func events(w http.ResponseWriter, text string) {
	w.Header().Set("Content-Type", "text/event-stream")
	_, _ = io.WriteString(w, text)
	_ = http.NewResponseController(w).Flush()
}

// A session of 2025-11-25 on HTTP: the agent gets each message as a line with the bytes of
// the server, from the stream of the server, from the stream of a call that the server
// ends early, and from a JSON body.
func TestRemoteSession(t *testing.T) {
	const (
		notification = `{ "jsonrpc":"2.0", "method":"notifications/message","params":{"data":"é ü <"} }`
		question     = `{"jsonrpc":"2.0","id":1,"method":"roots/list"}`
		progress     = `{"jsonrpc":"2.0","method":"notifications/progress","params":{"progress":1e0}}`
	)
	f := newFakeContinua(t)
	server := newSessionServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		if m.method != methodToolsCall {
			answerJSON(w, m, "{ \"a\" : 1.0,\n  \"b\":\"x y\" }")
			return
		}
		events(w, "id: e1\ndata:\n\nretry: 1\nevent: message\ndata: "+progress+"\n\n")
	}, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Last-Event-ID") == "e1" {
			events(w, "event: other\ndata: x\n\ndata: "+fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":%s}`, doneResult)+"\n\n")
			return
		}
		events(w, ": hello\r\n\r\ndata: "+notification+"\r\n\r\ndata: "+question+"\n\n")
		<-r.Context().Done()
	})
	s := startShim(t, f, server.URL, func(cfg *Config) { cfg.Header.Set("X-Key", "k") })
	s.send(initializeLine)
	assert.Equal(t, `{"jsonrpc":"2.0","id":0,"result":`+initializeResult+`}`, s.next())
	s.send(initializedLine)
	assert.Equal(t, notification, s.next())
	assert.Equal(t, question, s.next())
	const answer = `{"jsonrpc":"2.0","id":1,"result":{"roots":[]}}`
	s.send(answer)
	s.call(1)
	assert.Equal(t, progress, s.next())
	assert.Equal(t, doneLine(1), s.next())
	s.send(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	assert.Equal(t, `{"jsonrpc":"2.0","id":2,"result":{"a":1.0,"b":"x y"}}`, s.next(), "only a message with line breaks changes")
	assert.Empty(t, s.log())

	assert.NotNil(t, requireSent[completeRequest](t, f, "complete", 1).Result)
	assert.Equal(t, answer, string(server.received("")[0].line))
	server.mcpServer.mu.Lock()
	defer server.mcpServer.mu.Unlock()
	for _, p := range server.got {
		assert.Equal(t, "k", p.header.Get("X-Key"))
		assert.Equal(t, "application/json, text/event-stream", p.header.Get("Accept"))
		if p.method != methodInitialize {
			assert.Equal(t, "session-1", p.header.Get("Mcp-Session-Id"), p.method)
			assert.Equal(t, "2025-11-25", p.header.Get("MCP-Protocol-Version"), p.method)
		}
	}
	ended := server.sent(http.MethodDelete)
	require.Len(t, ended, 1, "the shim ends the session")
	assert.Equal(t, "session-1", ended[0].Header.Get("Mcp-Session-Id"))
}

// A server that ended the session did not run the call, so the shim opens a new session
// and sends the call there. The agent sees neither.
func TestRemoteSessionEnds(t *testing.T) {
	f := newFakeContinua(t)
	server := newSessionServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		answerJSON(w, m, doneResult)
	}, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusMethodNotAllowed) })
	s := startShim(t, f, server.URL)
	s.send(initializeLine)
	s.next()
	s.send(initializedLine)
	server.mu.Lock()
	server.session = "lost"
	server.mu.Unlock()
	s.call(1)
	assert.Equal(t, doneLine(1), s.next())
	calls := server.received(methodToolsCall)
	require.Len(t, calls, 2)
	assert.Equal(t, "session-2", calls[1].header.Get("Mcp-Session-Id"))
	initializes := server.received(methodInitialize)
	require.Len(t, initializes, 2)
	assert.Equal(t, initializeLine, string(initializes[1].line))
	assert.Empty(t, initializes[1].header.Get("Mcp-Session-Id"))
	assert.Len(t, server.received(methodInitialized), 2)
	requireSent[completeRequest](t, f, "complete", 1)
}

const metaJSON = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}`

// From 2026-07-28 on, a request stands alone and its headers repeat parts of its body.
func TestRemoteWithoutSession(t *testing.T) {
	f := newFakeContinua(t)
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		if m.method == methodToolsList {
			answerJSON(w, m, `{"tools":[{"name":"write","inputSchema":{"type":"object","properties":{`+
				`"region":{"type":"string","x-mcp-header":"Region"},"n":{"type":"integer","x-mcp-header":"N"},"none":{"type":"string","x-mcp-header":"None"},`+
				`"plain":{"type":"string"},"in":{"type":"object","properties":{"dry":{"type":"boolean","x-mcp-header":"Dry"}}}}}}]}`)
			return
		}
		answerJSON(w, m, doneResult)
	}, nil)
	s := startShim(t, f, server.URL)
	for id, line := range []string{
		`"method":"tools/list","params":{` + metaJSON + `}`,
		`"method":"tools/call","params":{"name":"write","arguments":{"region":"Zürich","n":42,"none":null,"plain":"x","in":{"dry":true}},` + metaJSON + `}`,
		`"method":"resources/read","params":{"uri":"file:///a b",` + metaJSON + `}`,
		`"method":"prompts/get","params":{"name":" p",` + metaJSON + `}`,
	} {
		s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,%s}`, id, line))
		s.next()
	}
	want := map[string]map[string]string{
		"tools/list": {"Mcp-Name": ""},
		"tools/call": {
			"Mcp-Name": "write", "Mcp-Param-Region": "=?base64?WsO8cmljaA==?=", "Mcp-Param-N": "42", "Mcp-Param-Dry": "true",
			"Mcp-Param-None": "", "Mcp-Param-Plain": "",
		},
		"resources/read": {"Mcp-Name": "file:///a b"},
		"prompts/get":    {"Mcp-Name": "=?base64?IHA=?="},
	}
	for method, headers := range want {
		got := server.received(method)
		require.Len(t, got, 1, method)
		assert.Equal(t, method, got[0].header.Get("Mcp-Method"))
		assert.Equal(t, "2026-07-28", got[0].header.Get("MCP-Protocol-Version"))
		assert.Empty(t, got[0].header.Get("Mcp-Session-Id"))
		for name, value := range headers {
			assert.Equal(t, value, got[0].header.Get(name), "%s of %s", name, method)
		}
	}
	end := requireSent[completeRequest](t, f, "complete", 1)
	assert.NotNil(t, end.Result)
}

// The end of its stream cancels a request of 2026-07-28. The call may have run, so the
// shim records its end with an unknown outcome.
func TestRemoteCancelWithoutSession(t *testing.T) {
	f := newFakeContinua(t)
	ended := make(chan struct{})
	server := newMCPServer(t, func(w http.ResponseWriter, r *http.Request, m *message) {
		if m.method != methodToolsCall {
			answerJSON(w, m, doneResult)
			return
		}
		events(w, ": working\n\n")
		<-r.Context().Done()
		close(ended)
	}, nil)
	s := startShim(t, f, server.URL)
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"write",` + metaJSON + `}}`)
	require.Eventually(t, func() bool { return len(server.received(methodToolsCall)) == 1 }, testTimeout, time.Millisecond)
	s.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	<-ended
	s.send(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	assert.Equal(t, doneLine(2), s.next(), "a cancelled call has no answer")
	// The call may have run, and no result can come: it is in doubt at once, so an equal call
	// of the session does not run again (#585).
	end := requireSent[completeRequest](t, f, "complete", 1)
	assert.True(t, *end.OutcomeUnknown)
	assert.True(t, *end.Undelivered)
	s.end()
	assert.Empty(t, server.received(methodCancelled))
	assert.Empty(t, f.sent("abandon"))
}

// Before 2026-07-28 a call that the agent cancelled after it went upstream can still get its
// result. The next equal call waits for it. Without it, the shim records that the call is in
// doubt before that call begins, so continua does not run it again in silence (#585).
func TestRemoteCancelInSession(t *testing.T) {
	f := newFakeContinua(t)
	gone := make(chan struct{})
	server := newSessionServer(t, func(w http.ResponseWriter, r *http.Request, m *message) {
		if m.method == methodToolsCall && string(m.id) == "1" {
			events(w, ": working\n\n")
			<-gone // no result
			return
		}
		answerJSON(w, m, doneResult)
	}, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusMethodNotAllowed) })
	s := startShim(t, f, server.URL)
	s.send(initializeLine)
	s.next()
	s.send(initializedLine)
	s.call(1)
	require.Eventually(t, func() bool { return len(server.received(methodToolsCall)) == 1 }, testTimeout, time.Millisecond)
	s.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	s.call(2)
	assert.Equal(t, doneLine(2), s.next())

	end := requireSent[completeRequest](t, f, "complete", 2)
	assert.NotNil(t, end.Result, "the second call")
	f.mu.Lock()
	var ops []string
	for _, r := range f.requests {
		if r.op == "begin" || r.op == "complete" {
			ops = append(ops, r.op)
		}
	}
	first := f.sentLocked("complete")[0]
	f.mu.Unlock()
	assert.Equal(t, []string{"begin", "complete", "begin", "complete"}, ops, "the second call begins after the record")
	var unknown completeRequest
	require.NoError(t, json.Unmarshal(first.body, &unknown))
	assert.True(t, *unknown.OutcomeUnknown)
	assert.True(t, *unknown.Undelivered)
	close(gone)
	s.end()
}

// A call that gets no answer is abandoned when it did not run for sure. Otherwise its
// outcome is unknown.
func TestRemoteCallWithoutAnswer(t *testing.T) {
	hijack := func(w http.ResponseWriter) net.Conn {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			panic(err)
		}
		return conn
	}
	tests := []struct {
		name   string
		answer func(w http.ResponseWriter, m *message)
		// want is the text of the cause, and unknown is true when the call may have run.
		want    string
		unknown bool
	}{
		{"refused", func(w http.ResponseWriter, _ *message) { http.Error(w, "no token", http.StatusUnauthorized) },
			"it answered HTTP 401 Unauthorized: no token", false},
		{"refused with a JSON-RPC error", func(w http.ResponseWriter, _ *message) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":null,"error":{"code":-32020,"message":"Header mismatch"}}`)
		}, "it answered HTTP 400 Bad Request: Header mismatch (JSON-RPC error -32020)", false},
		{"redirected", func(w http.ResponseWriter, _ *message) {
			w.Header().Set("Location", "https://other.example.com/mcp")
			w.WriteHeader(http.StatusTemporaryRedirect)
		}, "it answered HTTP 307 Temporary Redirect: it redirects to https://other.example.com/mcp", false},
		{"redirected with a secret", func(w http.ResponseWriter, _ *message) {
			w.Header().Set("Location", "https://me:s3cret@other.example.com/mcp?token=s3cret#s3cret")
			w.WriteHeader(http.StatusTemporaryRedirect)
		}, "it answered HTTP 307 Temporary Redirect: it redirects to https://other.example.com/mcp", false},
		{"redirected to its outcome", func(w http.ResponseWriter, _ *message) {
			w.Header().Set("Location", "/done?token=s3cret")
			w.WriteHeader(http.StatusSeeOther)
		}, "/done", true},
		{"too slow", func(w http.ResponseWriter, _ *message) { w.WriteHeader(http.StatusRequestTimeout) },
			"it answered HTTP 408 Request Timeout", true},
		{"failed", func(w http.ResponseWriter, _ *message) { w.WriteHeader(http.StatusBadGateway) },
			"it answered HTTP 502 Bad Gateway", true},
		{"accepted only", func(w http.ResponseWriter, _ *message) { w.WriteHeader(http.StatusAccepted) },
			"it answered HTTP 202 Accepted without a response", true},
		{"the connection breaks", func(w http.ResponseWriter, _ *message) { _ = hijack(w).Close() }, "EOF", true},
		{"the stream ends", func(w http.ResponseWriter, _ *message) { events(w, ": working\n\n") },
			"the stream ended before the answer", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeContinua(t)
			server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) { tt.answer(w, m) }, nil)
			s := startShim(t, f, server.URL+"/?key=s3cret")
			s.call(1)
			text := s.nextToolError(1)
			assert.Contains(t, text, tt.want)
			assert.NotContains(t, text, "s3cret")
			if tt.unknown {
				assert.Contains(t, text, "The call may have run. Do not call the tool again. Ask the user to check whether the call took effect.")
				end := requireSent[completeRequest](t, f, "complete", 1)
				assert.True(t, *end.OutcomeUnknown)
				assert.Contains(t, *end.Error, tt.want)
				assert.NotContains(t, *end.Error, "s3cret")
			} else {
				assert.Contains(t, text, "This call did not run")
				requireSent[abandonRequest](t, f, "abandon", 1)
			}
			s.end()
			assert.Len(t, server.received(methodToolsCall), 1, "the shim never sends a call again")
			assert.Equal(t, tt.unknown, len(f.sent("abandon")) == 0)
			assert.Equal(t, tt.unknown, len(f.sent("complete")) == 1)
		})
	}
}

// Other code of the process closes the idle connections of http.DefaultTransport, as each
// httptest.Server.Close does. net/http puts a connection back into the pool before it returns
// a response without a body, and that response is lost when the connection closes between the
// two. So the shim must not share that transport.
func TestRemoteKeepsItsConnections(t *testing.T) {
	addresses := make(chan string, 2)
	server := newMCPServer(t, func(w http.ResponseWriter, r *http.Request, _ *message) {
		addresses <- r.RemoteAddr
		w.WriteHeader(http.StatusUnauthorized)
	}, nil)
	s := startShim(t, newFakeContinua(t), server.URL)
	s.call(1)
	s.nextToolError(1)
	http.DefaultTransport.(*http.Transport).CloseIdleConnections()
	s.call(2)
	s.nextToolError(2)
	assert.Equal(t, <-addresses, <-addresses, "the second call uses the connection of the first")
}

// A server that nobody listens for did not get the call. Any request gets an error.
func TestRemoteThatIsDown(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	f := newFakeContinua(t)
	s := startShim(t, f, down.URL)
	s.send(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	assert.Contains(t, s.next(), `{"jsonrpc":"2.0","id":1,"error":{"code":-32603,"message":"The MCP server toy did not answer: dial tcp`)
	s.call(2)
	assert.Contains(t, s.nextToolError(2), "This call did not run: it did not reach the MCP server toy (dial tcp")
	requireSent[abandonRequest](t, f, "abandon", 1)
	s.send(initializedLine)
	assert.Contains(t, s.log(), "the MCP server toy did not accept a message: dial tcp")
}

// A response with an error status that answers the call passes like any other.
func TestRemoteErrorResponse(t *testing.T) {
	const line = `{"jsonrpc":"2.0","id":1,"error":{"code":-32601,"message":"No such tool"}}`
	f := newFakeContinua(t)
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, _ *message) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, line)
	}, nil)
	s := startShim(t, f, server.URL)
	s.call(1)
	assert.Equal(t, line, s.next())
	end := requireSent[completeRequest](t, f, "complete", 1)
	assert.Equal(t, "No such tool (JSON-RPC error -32601)", *end.Error)
	assert.False(t, *end.OutcomeUnknown)
}

// A line of a stream can end with CR, LF or both, and the stream can start with a byte
// order mark.
func TestReadEvents(t *testing.T) {
	for name, stream := range map[string]string{
		"LF":         "id: 1\ndata: a\ndata: b\n\ndata: c\n\n",
		"CRLF":       "id: 1\r\ndata: a\r\ndata: b\r\n\r\ndata: c\r\n\r\n",
		"CR":         "id: 1\rdata: a\rdata: b\r\rdata: c\r\r",
		"mixed":      "id: 1\rdata: a\r\ndata: b\n\rdata: c\n\r\n",
		"BOM":        "\xef\xbb\xbfid: 1\ndata: a\ndata: b\n\ndata: c\n\n",
		"incomplete": "id: 1\ndata: a\ndata: b\n\ndata: c\n\ndata: d\n",
	} {
		for _, r := range []io.Reader{strings.NewReader(stream), iotest.OneByteReader(strings.NewReader(stream))} {
			var got []string
			require.NoError(t, readEvents(r, func(e *event) { got = append(got, e.id+":"+string(e.data)) }), name)
			assert.Equal(t, []string{"1:a\nb", ":c"}, got, name)
		}
	}
}

// An event that ends with CR does not wait for the next byte.
func TestReadEventsAtOnce(t *testing.T) {
	r, w := io.Pipe()
	got := make(chan string, 1)
	go func() { _ = readEvents(r, func(e *event) { got <- string(e.data) }) }()
	_, err := io.WriteString(w, "data: a\r\r")
	require.NoError(t, err)
	select {
	case data := <-got:
		assert.Equal(t, "a", data)
	case <-time.After(testTimeout):
		require.FailNow(t, "the event waits")
	}
	require.NoError(t, w.Close())
}

// A redirect can lead to another path of the same server only.
func TestRemoteRedirect(t *testing.T) {
	f := newFakeContinua(t)
	server := newMCPServer(t, func(w http.ResponseWriter, r *http.Request, m *message) {
		if r.URL.Path == "/mcp" {
			http.Redirect(w, r, "/mcp/", http.StatusPermanentRedirect)
			return
		}
		answerJSON(w, m, doneResult)
	}, nil)
	s := startShim(t, f, server.URL+"/mcp")
	s.call(1)
	assert.Equal(t, doneLine(1), s.next())
}

func TestHeaderText(t *testing.T) {
	for text, want := range map[string]string{
		"us-west1":           "us-west1",
		"two words":          "two words",
		"":                   "",
		" padded ":           "=?base64?IHBhZGRlZCA=?=",
		"日本語":                "=?base64?5pel5pys6Kqe?=",
		"line1\nline2":       "=?base64?bGluZTEKbGluZTI=?=",
		"=?base64?literal?=": "=?base64?PT9iYXNlNjQ/bGl0ZXJhbD89?=",
	} {
		assert.Equal(t, want, headerText(text))
	}
}

// An upstream can be too busy with a call to accept its cancellation. Continua hears of each
// cancellation at once all the same.
func TestRemoteThatDoesNotAcceptACancellation(t *testing.T) {
	f := newFakeContinua(t)
	busy := make(chan struct{})
	server := newSessionServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		if m.method == methodToolsCall || m.method == methodCancelled {
			<-busy
		}
		answerJSON(w, m, doneResult)
	}, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusMethodNotAllowed) })
	s := startShim(t, f, server.URL)
	s.send(initializeLine)
	s.next()
	s.send(initializedLine)
	const calls = 2
	for id := 1; id <= calls; id++ {
		s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"write","arguments":{"n":%d}}}`, id, id))
	}
	require.Eventually(t, func() bool { return len(server.received(methodToolsCall)) == calls }, testTimeout, time.Millisecond)
	for id := 1; id <= calls; id++ {
		s.send(fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":%d}}`, id))
	}
	requireSent[completeRequest](t, f, "cancelled", calls)
	assert.Eventually(t, func() bool { return len(server.received(methodCancelled)) == calls }, testTimeout, time.Millisecond)
	close(busy)
	s.end()
}
