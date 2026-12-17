package shim

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contract "github.com/continua-ai/continua/contracts/generated/go"
)

type (
	beginRequest    = contract.CallBeginRequest
	completeRequest = contract.CallCompleteRequest
	abandonRequest  = contract.CallAbandonRequest
)

func TestACallIsJournaled(t *testing.T) {
	f, server := newFakeContinua(t), newDoneServer(t)
	s := startShim(t, f, server.URL)
	s.send(`{"jsonrpc":"2.0","id":"a","method":"tools/call","params":{"name":"write","arguments":{"big":12345678901234567890},` +
		`"_meta":{"traceparent":"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01","baggage":"k=v"}}}`)
	assert.Equal(t, `{"jsonrpc":"2.0","id":"a","result":`+doneResult+`}`, s.next())

	begin := requireSent[beginRequest](t, f, "begin", 1)
	executor := requireSent[contract.ExecutorRegisterRequest](t, f, "register", 1)
	assert.Equal(t, executor.ExecutorId, begin.ExecutorId)
	assert.Equal(t, executor.ExecutorId, begin.PassId)
	assert.Equal(t, int32(1), begin.Occurrence)
	assert.Equal(t, contract.CallKindMcp, begin.Kind)
	assert.Equal(t, "toy", *begin.Server)
	assert.Equal(t, "write", *begin.Tool)
	assert.Equal(t, `"a"`, *begin.JsonrpcId)
	assert.Equal(t, "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", begin.TraceContext.Traceparent)
	assert.Equal(t, "k=v", *begin.TraceContext.Baggage)
	assert.Contains(t, string(f.sent("begin")[0].body), "12345678901234567890", "a large number keeps its digits")

	end := requireSent[map[string]json.RawMessage](t, f, "complete", 1)
	assert.Equal(t, doneResult, string(end["result"]))
	assert.Equal(t, "/v1/runs/"+f.run.String()+"/calls/1:complete", f.sent("complete")[0].path)
}

// Each begin that continua answered counts, also a denied one, but not the begin of a call
// that the shim abandoned.
func TestOccurrences(t *testing.T) {
	f, server := newFakeContinua(t), newDoneServer(t)
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		switch {
		case op == "begin" && n == 2:
			_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":2,"action":"deny","reason":"No."}`, f.run)
			return true
		case op == "begin" && n == 3:
			_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":3,"action":"replay","result":{"content":[],"n":1e400,"s":"é <"}}`, f.run)
			return true
		}
		return false
	}
	s := startShim(t, f, server.URL)
	var occurrences []int32
	made := func() {
		begin := requireSent[beginRequest](t, f, "begin", len(occurrences)+1)
		occurrences = append(occurrences, begin.Occurrence)
	}
	s.call(1)
	assert.Equal(t, doneLine(1), s.next())
	made()
	s.call(2)
	assert.Equal(t, "No. Do not call the tool again. Ask the user what to do.", s.nextToolError(2))
	made()
	s.call(3)
	assert.Equal(t, `{"jsonrpc":"2.0","id":3,"result":{"content":[],"n":1e400,"s":"é <"}}`, s.next(), "the recorded result as it is")
	made()
	s.call(4)
	assert.Equal(t, doneLine(4), s.next())
	made()
	s.send(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"write","arguments":{"n":2}}}`)
	assert.Equal(t, doneLine(5), s.next())
	made()
	assert.Equal(t, []int32{1, 2, 3, 4, 1}, occurrences)
	assert.Len(t, server.received(methodToolsCall), 3)
}

func TestPasses(t *testing.T) {
	p, run := newPasses(), uuid.New()
	for want := range int32(3) {
		require.Equal(t, want+1, p.next("", "k"))
		p.count("", run, "k", want+1)
	}
	p.uncount(run, "k", 2)
	assert.Equal(t, int32(2), p.next("", "k"), "the abandoned call")
	p.count("", run, "k", 2)
	assert.Equal(t, int32(4), p.next("", "k"))
	assert.Equal(t, int32(1), p.next("", "other"))
	assert.Equal(t, int32(1), p.next("trace t", "k"), "a hint that no call had yet")
	p.count("trace t", run, "other", 1)
	assert.Equal(t, int32(4), p.next("trace t", "k"), "two hints can be one run")
}

// When continua goes away after execute, the agent gets its result, the shim repeats the
// completion until continua has it, and the call does not go upstream again.
func TestTheEndOfACallIsRecordedLater(t *testing.T) {
	f, server := newFakeContinua(t), newDoneServer(t)
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		return op == "complete" && n <= 3 && apiFailure(w, http.StatusServiceUnavailable, "engine_busy")
	}
	s := startShim(t, f, server.URL)
	s.call(1)
	assert.Equal(t, doneLine(1), s.next())
	end := requireSent[completeRequest](t, f, "complete", 4)
	assert.Equal(t, requireSent[beginRequest](t, f, "begin", 1).ClientCallId, end.ClientCallId)
	assert.Empty(t, s.log())
	assert.Len(t, server.received(methodToolsCall), 1)
}

func TestAResultThatContinuaRefuses(t *testing.T) {
	f, server := newFakeContinua(t), newDoneServer(t)
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		return op == "complete" && n == 1 && apiFailure(w, http.StatusRequestEntityTooLarge, "request_too_large")
	}
	s := startShim(t, f, server.URL)
	s.call(1)
	assert.Equal(t, doneLine(1), s.next())
	end := requireSent[completeRequest](t, f, "complete", 2)
	assert.Nil(t, end.Result)
	assert.Equal(t, "The call ran, and its result was too large to record.", *end.Error)
}

// A begin whose answer is lost is sent again with the same id. When it never gets an
// answer, the call does not run, and the shim abandons the step that continua may have.
func TestALostBegin(t *testing.T) {
	f, server := newFakeContinua(t), newDoneServer(t)
	var lost atomic.Int64
	lost.Store(2)
	f.answer = func(op string, n int, _ http.ResponseWriter) bool {
		if op == "begin" && int64(n) <= lost.Load() {
			panic(http.ErrAbortHandler)
		}
		return false
	}
	s := startShim(t, f, server.URL)
	s.call(1)
	assert.Equal(t, doneLine(1), s.next())
	last := requireSent[beginRequest](t, f, "begin", 3)
	var first beginRequest
	require.NoError(t, json.Unmarshal(f.sent("begin")[0].body, &first))
	assert.Equal(t, first.ClientCallId, last.ClientCallId)
	assert.Empty(t, f.sent("abandon"))

	// The agent cancels the next call while its begin has no answer.
	lost.Store(math.MaxInt64)
	s.call(2)
	require.Eventually(t, func() bool { return len(f.sent("begin")) >= 5 }, testTimeout, time.Millisecond)
	s.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`)
	s.send(`{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	assert.Equal(t, doneLine(3), s.next(), "a cancelled call has no answer")
	lost.Store(0)
	abandoned := requireSent[abandonRequest](t, f, "abandon", 1)
	assert.NotEqual(t, first.ClientCallId, abandoned.ClientCallId)
	s.end()
	assert.Len(t, server.received(methodToolsCall), 1)
	assert.Empty(t, server.received(methodCancelled), "the server does not know the cancelled call")
}

// Continua can refuse a call. The call does not run, and the model reads why.
func TestACallThatContinuaRefuses(t *testing.T) {
	const refused = "This call did not run, because Continua did not record it: The test says "
	tests := []struct {
		name     string
		status   int
		code     string
		failOpen bool
		want     string
	}{
		{"the run ended", http.StatusConflict, "run_ended", false, refused + "run_ended."},
		{"the run ended, fail open", http.StatusConflict, "run_ended", true, refused + "run_ended."},
		{"too large", http.StatusRequestEntityTooLarge, "payload_too_large", false, refused + "payload_too_large."},
		{"too large, fail open", http.StatusRequestEntityTooLarge, "payload_too_large", true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			f.answer = func(op string, _ int, w http.ResponseWriter) bool {
				return op == "begin" && apiFailure(w, tt.status, tt.code)
			}
			s := startShim(t, f, server.URL, func(cfg *Config) { cfg.FailOpen = tt.failOpen })
			s.call(1)
			if tt.want != "" {
				assert.Equal(t, tt.want, s.nextToolError(1))
				assert.Empty(t, server.received(methodToolsCall))
				return
			}
			assert.Equal(t, doneLine(1), s.next())
			assert.Contains(t, s.log(), "sent a call of toy/write unrecorded, because Continua did not record it: The test says "+tt.code)
			assert.Empty(t, f.sent("complete"))
		})
	}
}

func TestReplayOfATruncatedResult(t *testing.T) {
	f, server := newFakeContinua(t), newDoneServer(t)
	f.answer = func(op string, _ int, w http.ResponseWriter) bool {
		if op == "begin" {
			_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":1,"action":"replay","truncated":true}`, f.run)
		}
		return op == "begin"
	}
	s := startShim(t, f, server.URL)
	s.call(1)
	assert.Contains(t, s.nextToolError(1), "This call ran before, in this run, and does not run again.")
	assert.Empty(t, server.received(methodToolsCall))
}

// A tools/call that the shim cannot journal does not pass.
func TestMalformedCalls(t *testing.T) {
	f := newFakeContinua(t)
	release := make(chan struct{})
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		if m.method == methodToolsCall {
			<-release
		}
		answerJSON(w, m, doneResult)
	}, nil)
	s := startShim(t, f, server.URL)
	s.send(`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"write"}}`)
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{}}`)
	assert.JSONEq(t, `{"jsonrpc":"2.0","id":1,"error":{"code":-32602,"message":"A tools/call needs the name of a tool."}}`, s.next())
	s.send(`[{"jsonrpc":"2.0","id":2,"method":"ping"},{"jsonrpc":"2.0","method":"x"},{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"write"}}]`)
	for _, id := range []string{"2", "3"} {
		line := s.next()
		assert.Contains(t, line, `"id":`+id+`,"error":{"code":-32600,"message":"Continua cannot pass this JSON-RPC batch, so it sent no part of it.`)
	}
	s.call(4)
	s.call(4)
	assert.JSONEq(t, `{"jsonrpc":"2.0","id":4,"error":{"code":-32600,"message":"A tools/call with this id is still in flight."}}`, s.next())
	close(release)
	assert.Equal(t, doneLine(4), s.next())
	assert.Contains(t, s.log(), "dropped a tools/call without an id")
	assert.Len(t, server.received(methodToolsCall), 1)
	assert.Empty(t, server.received("ping"), "no part of a batch passes")
	assert.Len(t, f.sent("begin"), 1)
}

// The calls go upstream in the order of the agent, also when continua answers the first
// one late, and other messages do not wait for them.
func TestCallsKeepTheirOrder(t *testing.T) {
	f := newFakeContinua(t)
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		return op == "begin" && n == 1 && apiFailure(w, http.StatusServiceUnavailable, "engine_busy")
	}
	release := make(chan struct{})
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		if m.method == methodToolsCall {
			<-release
		}
		answerJSON(w, m, doneResult)
	}, nil)
	s := startShim(t, f, server.URL)
	const n = 5
	for id := range n {
		s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"write","arguments":{"n":%d}}}`, id, id))
	}
	s.send(`{"jsonrpc":"2.0","id":100,"method":"ping"}`)
	assert.Equal(t, doneLine(100), s.next(), "a ping does not wait for the calls")
	require.Eventually(t, func() bool { return len(server.received(methodToolsCall)) == n }, testTimeout, time.Millisecond)
	close(release)
	for range n {
		s.next()
	}
	for i, begin := range f.sent("begin")[1:] {
		assert.Contains(t, string(begin.body), fmt.Sprintf(`"args":{"n":%d}`, i))
	}
}

// The catalog of a run is the result of the last full tools/list, with all its pages.
func TestToolCatalog(t *testing.T) {
	f := newFakeContinua(t)
	tools := `{"tools":[{"name":"a","n":1e400}],"nextCursor":"2"}`
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		switch {
		case m.method != methodToolsList:
			answerJSON(w, m, doneResult)
		case string(m.fields()["cursor"]) == `"2"`:
			answerJSON(w, m, `{"tools":[{"name":"b"}],"x":1}`)
		default:
			answerJSON(w, m, tools)
		}
	}, nil)
	s := startShim(t, f, server.URL)
	list := func(id int, params string) {
		s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/list","params":%s}`, id, params))
		s.next()
	}
	list(1, `{}`)
	list(2, `{"cursor":"2"}`)
	s.call(3)
	s.next()
	requireSent[json.RawMessage](t, f, "catalog", 1)
	first := f.sent("catalog")[0]
	assert.Equal(t, "/v1/runs/"+f.run.String()+"/tool-catalogs/toy", first.path)
	assert.Equal(t, `{"tools":[{"name":"a","n":1e400},{"name":"b"}],"x":1}`+"\n", string(first.body))

	s.call(4)
	s.next()
	tools = `{"tools":[{"name":"c"}]}`
	list(5, `{}`)
	requireSent[json.RawMessage](t, f, "catalog", 2)
	assert.Equal(t, tools+"\n", string(f.sent("catalog")[1].body), "a new list replaces the old one, and a call stores nothing")
}

// The shim tells continua who the agent is before the call that shows it.
func TestClientInfo(t *testing.T) {
	f, server := newFakeContinua(t), newDoneServer(t)
	s := startShim(t, f, server.URL)
	s.send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","clientInfo":{"name":"one","version":"1"}}}`)
	s.next()
	s.call(2)
	s.next()
	registered := f.sent("register")
	var executor contract.ExecutorRegisterRequest
	require.NoError(t, json.Unmarshal(registered[len(registered)-1].body, &executor))
	assert.Equal(t, "one", executor.ClientInfo.Name)

	s.send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"write","_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"two","version":"2"}}}}`)
	s.next()
	executor = requireSent[contract.ExecutorRegisterRequest](t, f, "register", len(registered)+1)
	assert.Equal(t, "two", executor.ClientInfo.Name)
	assert.Equal(t, "2", *executor.ClientInfo.Version)
}

// A shim without a run id lets continua find the run. With one it names the run.
func TestRunID(t *testing.T) {
	f, server := newFakeContinua(t), newDoneServer(t)
	s := startShim(t, f, server.URL)
	s.call(1)
	s.next()
	assert.Equal(t, "/v1/calls:resolve", f.sent("begin")[0].path)

	bound, run := newFakeContinua(t), uuid.New()
	s = startShim(t, bound, server.URL, func(cfg *Config) { cfg.RunID = &run })
	s.call(1)
	s.next()
	assert.Equal(t, "/v1/runs/"+run.String()+"/calls:begin", bound.sent("begin")[0].path)
	assert.Equal(t, run, *requireSent[contract.ExecutorRegisterRequest](t, bound, "register", 1).RunId)
}

// Continua gets no secret of the command or of the URL, and a hash that changes with it.
func TestExecutorHasNoSecrets(t *testing.T) {
	executor := func(cfg *Config) *contract.ExecutorRegisterRequest {
		cfg.Server = "toy"
		e, err := newExecutor(cfg)
		require.NoError(t, err)
		return e
	}
	argv := []string{"npx", "server", "--api-key", "hunter2", "--token=t0psecret", "--port", "80"}
	one := executor(&Config{Argv: argv})
	assert.Equal(t, []string{"npx", "server", "--api-key", "[SECRET_1]", "--token=[SECRET_2]", "--port", "80"}, *one.UpstreamArgv)
	argv[3] = "hunter3"
	two := executor(&Config{Argv: argv})
	assert.Equal(t, *one.UpstreamArgv, *two.UpstreamArgv)
	assert.NotEqual(t, *one.UpstreamSha256, *two.UpstreamSha256)
	assert.Equal(t, *two.UpstreamSha256, *executor(&Config{Argv: argv}).UpstreamSha256)
	assert.NotEqual(t, one.ExecutorId, two.ExecutorId, "each process is an executor of its own")

	remote := executor(&Config{URL: "https://me:pw@mcp.example.com:8443/s/c2VjcmV0/mcp?key=k1"})
	assert.Equal(t, "https://mcp.example.com:8443", *remote.UpstreamUrl)
	assert.Nil(t, remote.UpstreamArgv)
	assert.Len(t, *remote.UpstreamSha256, 64)
	_, err := newExecutor(&Config{URL: "https://u:pw@x:port/"})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "pw")
}

// The end of the agent ends the attachment at once. The shim then waits for the calls in
// flight and records their results, and sends no other call.
func TestTheAgentEndsDuringACall(t *testing.T) {
	f := newFakeContinua(t)
	begun, answerBegin := make(chan struct{}), make(chan struct{})
	f.answer = func(op string, n int, _ http.ResponseWriter) bool {
		if op == "begin" && n == 2 {
			close(begun)
			<-answerBegin
		}
		return false
	}
	release := make(chan struct{})
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		<-release
		answerJSON(w, m, doneResult)
	}, nil)
	s := startShim(t, f, server.URL)
	s.call(1)
	require.Eventually(t, func() bool { return len(server.received(methodToolsCall)) == 1 }, testTimeout, time.Millisecond)
	s.call(2)
	s.call(3)
	<-begun
	require.NoError(t, s.in.Close())
	select {
	case <-f.detached:
	case <-time.After(testTimeout):
		require.FailNow(t, "the shim stays attached after the end of the agent")
	}
	close(answerBegin)
	for id := 2; id <= 3; id++ {
		assert.Equal(t, "This call did not run, because the agent ended first.", s.nextToolError(id))
	}
	close(release)
	assert.Equal(t, doneLine(1), s.next())
	<-s.ended
	assert.NotNil(t, requireSent[completeRequest](t, f, "complete", 1).Result)
	requireSent[abandonRequest](t, f, "abandon", 1)
	assert.Len(t, f.sent("begin"), 2, "a call after the end of the attachment has no begin")
	assert.Len(t, server.received(methodToolsCall), 1)
}
