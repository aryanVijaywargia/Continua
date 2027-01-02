package shim

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
)

// withUndo makes the fake continua give these compensations of its run, one for each poll.
func withUndo(t *testing.T, ids ...string) *fakeContinua {
	t.Helper()
	f := newFakeContinua(t)
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		if op != "poll" || n > len(ids) {
			return false
		}
		_, _ = fmt.Fprintf(w, `{"run_id":%q,"project_id":%q,"seq":9,"client_call_id":%q,"server":"toy","tool":"revert",
			"args":{"n":12345678901234567890,"text":"<&>"},"idempotency_key":"undo:run:7","attempt":1}`, f.run, uuid.Nil, ids[n-1])
		return true
	}
	return f
}

func (s *scene) initialize() {
	s.t.Helper()
	s.send(initializeLine)
	s.next()
	s.send(initializedLine)
}

// A compensation goes upstream on the connection of the agent once that one is initialized, with
// its idempotency key. The agent sees nothing of it.
func TestAnUndoGoesUpstream(t *testing.T) {
	t.Parallel()
	server := newDoneServer(t)
	f := withUndo(t, "u1", "u1", "u2") // the second is u1 again: continua did not get its end
	s := startShim(t, f, server.URL)
	s.initialize()
	requireSent[contract.CallCompleteRequest](t, f, "complete", 2)
	for i, sent := range f.sent("complete") {
		assert.Equal(t, fmt.Sprintf("/v1/runs/%s/calls/9:complete", f.run), sent.path)
		assert.JSONEq(t, fmt.Sprintf(`{"client_call_id":"u%d","result":%s}`, i+1, doneResult), string(sent.body))
	}
	calls := server.received(methodToolsCall)
	require.Len(t, calls, 2, "u1 did not run twice")
	assert.JSONEq(t, `{"name":"revert","arguments":{"n":12345678901234567890,"text":"<&>"},"_meta":{"continua/idempotencyKey":"undo:run:7"}}`,
		string(calls[0].params))
	assert.Contains(t, string(calls[0].line), "12345678901234567890")
	var poll contract.ExecutorPollRequest
	require.NoError(t, json.Unmarshal(f.sent("poll")[0].body, &poll))
	assert.Equal(t, []string{"toy"}, poll.Servers)
	assert.Equal(t, requireSent[contract.ExecutorRegisterRequest](t, f, "register", len(f.sent("register"))).ExecutorId, poll.ExecutorId)

	s.send(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	assert.Equal(t, doneLine(2), s.next(), "no message of the undo came first")
	assert.Empty(t, f.sent("begin"), "it is no call of the agent")
}

// An agent of 2026-07-28 does not initialize the connection. Its first request does.
func TestAnUndoAfterARequestWithoutASession(t *testing.T) {
	t.Parallel()
	server := newDoneServer(t)
	s := startShim(t, withUndo(t, "u1"), server.URL)
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
		`"io.modelcontextprotocol/clientInfo":{"name":"test","version":"1"},"io.modelcontextprotocol/clientCapabilities":{"sampling":{}}}}}`)
	s.next()
	requireSent[contract.CallCompleteRequest](t, s.continua, "complete", 1)
	call := server.received(methodToolsCall)[0]
	assert.JSONEq(t, `{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"test","version":"1"},
		"io.modelcontextprotocol/clientCapabilities":{},"continua/idempotencyKey":"undo:run:7"}`, string(call.fields()["_meta"]))
	assert.Equal(t, "revert", call.header.Get("Mcp-Name"))
}

// How each answer of the MCP server ends a compensation.
func TestTheEndOfAnUndo(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		answer  func(w http.ResponseWriter, m *message)
		want    string
		unknown bool
	}{
		"an error result": {func(w http.ResponseWriter, m *message) { answerJSON(w, m, `{"content":[],"isError":true}`) }, "", false},
		"an error": {func(w http.ResponseWriter, m *message) {
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"No such tool"}}`, m.id)
		}, "No such tool (JSON-RPC error -32602)", false},
		"a question":      {func(w http.ResponseWriter, m *message) { answerJSON(w, m, `{"resultType":"input_required"}`) }, `type "input_required"`, false},
		"no JSON":         {func(w http.ResponseWriter, m *message) { answerJSON(w, m, `{"content":[],"n":NaN}`) }, "may have run", true},
		"no answer":       {func(http.ResponseWriter, *message) { panic(http.ErrAbortHandler) }, "may have run", true},
		"a failed server": {func(w http.ResponseWriter, _ *message) { w.WriteHeader(http.StatusBadGateway) }, "may have run", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
				if m.method != methodToolsCall {
					answerJSON(w, m, `{}`)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				tt.answer(w, m)
			}, nil)
			f := withUndo(t, "u1")
			s := startShim(t, f, server.URL)
			s.initialize()
			end := requireSent[contract.CallCompleteRequest](t, f, "complete", 1)
			if tt.want == "" {
				assert.True(t, *end.IsError)
				assert.Nil(t, end.Error)
				return
			}
			require.NotNil(t, end.Error)
			assert.Contains(t, *end.Error, tt.want)
			assert.Equal(t, tt.unknown, end.OutcomeUnknown != nil && *end.OutcomeUnknown)
		})
	}
}

// A compensation that the MCP server refused as a request did not run.
func TestAnUndoThatIsNotSent(t *testing.T) {
	t.Parallel()
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		if m.method == methodToolsCall {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		answerJSON(w, m, `{}`)
	}, nil)
	f := withUndo(t, "u1")
	s := startShim(t, f, server.URL)
	s.initialize()
	end := requireSent[contract.CallAbandonRequest](t, f, "abandon", 1)
	assert.Equal(t, "u1", end.ClientCallId)
	assert.Contains(t, *end.Reason, "403")
	assert.Empty(t, f.sent("complete"))
}

// After an attempt without an answer, the MCP server gets time before the next attempt. When it is
// gone, there is none.
func TestTheNextUndoAfterALostOne(t *testing.T) {
	t.Parallel()
	var times []time.Time
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		if m.method == methodToolsCall {
			times = append(times, time.Now())
			status := http.StatusServiceUnavailable
			if len(times) == 2 {
				status = http.StatusTooManyRequests
			}
			w.WriteHeader(status)
			return
		}
		answerJSON(w, m, `{}`)
	}, nil)
	f := withUndo(t, "u1", "u2", "u3")
	s := startShim(t, f, server.URL)
	s.initialize()
	requireSent[contract.CallCompleteRequest](t, f, "complete", 2)
	requireSent[contract.CallAbandonRequest](t, f, "abandon", 1)
	assert.GreaterOrEqual(t, times[1].Sub(times[0]), lostDelay)
	assert.GreaterOrEqual(t, times[2].Sub(times[1]), 2*lostDelay)
}

// When the agent ends while a compensation runs, the shim waits for its result and records it.
func TestAnUndoOutlivesTheAgent(t *testing.T) {
	t.Parallel()
	arrived, release := make(chan struct{}), make(chan struct{})
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		if m.method == methodToolsCall {
			close(arrived)
			<-release
		}
		answerJSON(w, m, doneResult)
	}, nil)
	f := withUndo(t, "u1")
	s := startShim(t, f, server.URL)
	s.initialize()
	<-arrived
	_ = s.in.Close()
	<-f.detached
	close(release)
	s.end()
	assert.JSONEq(t, `{"client_call_id":"u1","result":`+doneResult+`}`, string(f.sent("complete")[0].body))
}

// A result over the limit of continua is no failure of the undo.
func TestAnUndoWithALargeResult(t *testing.T) {
	t.Parallel()
	f := withUndo(t, "u1")
	poll := f.answer
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		if op == "complete" && n == 1 {
			return apiFailure(w, http.StatusRequestEntityTooLarge, "request_too_large")
		}
		return poll(op, n, w)
	}
	s := startShim(t, f, newDoneServer(t).URL)
	s.initialize()
	end := requireSent[contract.CallCompleteRequest](t, f, "complete", 2)
	assert.Nil(t, end.Error)
	assert.Contains(t, fmt.Sprint(end.Result), "too large to record")
}

// The sessions of the HTTP front run compensations too, and their clients do not see them.
func TestAnUndoInTheFront(t *testing.T) {
	t.Parallel()
	server := newDoneServer(t)
	f := withUndo(t, "u1")
	front := NewFront(FrontOptions{API: f, Upstream: func(string) (*Upstream, bool, error) {
		return &Upstream{URL: server.URL}, true, nil
	}})
	t.Cleanup(front.Close)
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		front.Serve(w, r, Route{Project: "default", Server: "toy"})
	}))
	t.Cleanup(served.Close)
	session := ""
	post := func(line string) string {
		req, err := http.NewRequest(http.MethodPost, served.URL, strings.NewReader(line))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(sessionHeader, session)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		if session == "" {
			session = resp.Header.Get(sessionHeader)
		}
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return string(body)
	}
	post(initializeLine)
	assert.Empty(t, f.sent("poll"))
	post(initializedLine)
	requireSent[contract.CallCompleteRequest](t, f, "complete", 1)
	assert.Contains(t, post(`{"jsonrpc":"2.0","id":2,"method":"ping"}`), `"id":2`)
	assert.Len(t, server.received(methodToolsCall), 1)
}
