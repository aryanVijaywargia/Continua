package shim

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
	"github.com/aryanvijaywargia/continua/internal/engine/calls"
)

type (
	beginRequest    = contract.CallBeginRequest
	completeRequest = contract.CallCompleteRequest
	abandonRequest  = contract.CallAbandonRequest
	withdrawRequest = contract.CallWithdrawRequest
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
	assert.Equal(t, "false", string(end["undelivered"]))
	assert.Equal(t, "/v1/runs/"+f.run.String()+"/calls/1:complete", f.sent("complete")[0].path)
}

// The shim can die between the record of a write and its answer. So the record says that the answer
// follows, and the shim says it again once the agent has the answer (#903).
func TestContinuaLearnsThatTheAgentHasAnAnswer(t *testing.T) {
	t.Parallel()
	for _, effect := range []contract.StepEffect{contract.StepEffectWrite, contract.StepEffectRead} {
		t.Run(string(effect), func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			f.answer = func(op string, n int, w http.ResponseWriter) bool {
				if op != "begin" {
					return false
				}
				_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":%d,"action":"execute","effect":%q}`, f.run, n, effect)
				return true
			}
			s := startShim(t, f, server.URL)
			s.call(1)
			assert.Equal(t, doneLine(1), s.next())
			writes := effect == contract.StepEffectWrite
			end := requireSent[completeRequest](t, f, "complete", 1)
			assert.Equal(t, writes, *end.AnswerFollows)
			assert.False(t, *end.Undelivered)
			if writes {
				// The fake calls an end without a result and an error "cancelled".
				told := requireSent[completeRequest](t, f, "cancelled", 1)
				assert.Equal(t, completeRequest{ClientCallId: end.ClientCallId, Undelivered: end.Undelivered}, told)
				assert.Equal(t, f.sent("complete")[0].path, f.sent("cancelled")[0].path)
			}
			s.end()
			assert.Len(t, f.sent("complete"), 1)
			if !writes {
				assert.Empty(t, f.sent("cancelled"))
			}
		})
	}
}

// closedAgent is the output to an agent that has closed its end.
type closedAgent struct{}

func (closedAgent) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (closedAgent) Close() error              { return nil }

// A shim whose agent did not get the answer to a write does not wait for it at its end (#903).
func TestALostAnswerDoesNotHoldUpTheEnd(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		if op != "begin" {
			return false
		}
		_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":%d,"action":"execute","effect":%q}`, f.run, n, contract.StepEffectWrite)
		return true
	}
	s := startShim(t, f, server.URL, func(cfg *Config) { cfg.Stdout = closedAgent{} })
	s.call(1)
	end := requireSent[completeRequest](t, f, "complete", 2)
	assert.True(t, *end.Undelivered)
	select {
	case <-s.ended:
	case <-time.After(drainTimeout / 3):
		require.FailNow(t, "the shim does not end")
	}
	assert.Empty(t, f.sent("cancelled"), "the agent does not have the answer")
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
		case op == "begin" && n == 6:
			_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":2,"action":"deny","reason":"Its outcome is known now. %s"}`, f.run, calls.MakeAgain)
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
	s.call(6)
	assert.Equal(t, "Its outcome is known now. Make the call again.", s.nextToolError(6))
	made()
	assert.Equal(t, []int32{1, 2, 3, 4, 1, 5}, occurrences)
	assert.Len(t, server.received(methodToolsCall), 3)
}

func TestPasses(t *testing.T) {
	t.Parallel()
	p, run, tool := newPasses(), uuid.New(), "write"
	call := func(named uuid.UUID, key string) *call {
		return &call{named: named, keys: []callKey{{key: key}}, request: contract.CallBeginRequest{Tool: &tool}}
	}
	next := func(named uuid.UUID, key string) int32 { return p.begin(call(named, key)).occurrence }
	var begins [3]*begun
	for i := range begins {
		begins[i] = p.begin(call(uuid.Nil, "k"))
		require.EqualValues(t, i+1, begins[i].occurrence)
		p.count(begins[i], run)
	}
	p.uncount(begins[1], run)
	again := p.begin(call(uuid.Nil, "k"))
	assert.Equal(t, int32(2), again.occurrence, "the abandoned call")
	assert.NotEqual(t, begins[1].id, again.id)
	p.count(again, run)
	assert.Equal(t, int32(4), next(uuid.Nil, "k"))
	assert.Equal(t, int32(1), next(uuid.Nil, "other"))
	assert.Equal(t, int32(4), next(run, "k"), "a call that names the run")

	// Each run has its own numbers, and the next call is counted for the run of the last one.
	other := uuid.New()
	named := p.begin(call(other, "k"))
	assert.Equal(t, int32(1), named.occurrence, "a run that no call had yet")
	p.count(named, other)
	assert.Equal(t, int32(2), next(uuid.Nil, "k"))
	back := p.begin(call(uuid.Nil, "k"))
	assert.False(t, p.recount(back, run, tool, back.key))
	assert.Equal(t, run, back.run)
	assert.Equal(t, int32(4), back.occurrence)
	p.count(back, run)
	assert.Equal(t, int32(5), next(uuid.Nil, "k"))

	// A begin without an answer goes to the next call with its key, once. A call that names
	// another run does not get it.
	left := p.begin(call(uuid.Nil, "k"))
	assert.True(t, p.leave(left, true), "nobody asks for the answer yet")
	assert.Equal(t, int32(1), next(uuid.Nil, "another"))
	assert.NotSame(t, left, p.begin(call(other, "k")))
	require.Same(t, left, p.begin(call(uuid.Nil, "k")))
	assert.NotSame(t, left, p.begin(call(uuid.Nil, "k")))
	assert.False(t, p.leave(left, true), "the first call still asks")
	require.Same(t, left, p.begin(call(uuid.Nil, "k")))
	assert.False(t, p.settle(left, contract.CallActionExecute, nil), "a call has it")
	assert.False(t, p.settle(left, contract.CallActionReplay, &step{}), "the call that has the begin gets the result")
	assert.Nil(t, left.back)
	assert.True(t, p.leave(left, true))
	assert.True(t, p.settle(left, contract.CallActionExecute, nil))
	assert.NotSame(t, left, p.begin(call(uuid.Nil, "k")), "it is abandoned")

	// A recorded result that the agent did not get goes back to continua at once, and the next
	// identical call waits for the end of that (#742). When continua has the result back, the
	// call gets it with an id of its own. Else it gets the answer to the old id.
	unread := p.begin(call(uuid.Nil, "unread"))
	p.keep(unread, &step{seq: 7})
	require.Same(t, unread, p.begin(call(uuid.Nil, "unread")))
	id := unread.id
	p.givenBack(unread, true)
	<-unread.back
	p.afterGiveBack(unread)
	assert.NotEqual(t, id, unread.id, "continua has the result back")
	assert.Nil(t, unread.back)

	late := p.begin(call(uuid.Nil, "late"))
	assert.True(t, p.leave(late, true))
	assert.True(t, p.settle(late, contract.CallActionReplay, &step{seq: 8}), "the result goes back")
	assert.Equal(t, int64(8), late.recorded.seq)
	assert.True(t, p.leave(late, true))
	assert.False(t, p.settle(late, contract.CallActionReplay, &step{seq: 8}), "it goes back already")
	require.Same(t, late, p.begin(call(uuid.Nil, "late")))
	id = late.id
	p.givenBack(late, false)
	p.afterGiveBack(late)
	assert.Equal(t, id, late.id, "continua did not take the result back")
	assert.Nil(t, late.recorded)
}

// The shim counts a call for the run of the last one. When continua says that it belongs to
// another run, such as a new one after a long time, the shim sends the same begin again and
// counts from 1 there.
func TestTheRunChanges(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	first, second := f.run, uuid.New()
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		if op != "begin" || n < 3 {
			return false
		}
		if n == 3 {
			w.WriteHeader(http.StatusConflict)
			_, _ = fmt.Fprintf(w, `{"code":"run_changed","message":"The test says so.","run_id":%q}`, second)
			return true
		}
		_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":%d,"action":"execute"}`, second, n)
		return true
	}
	s := startShim(t, f, server.URL)
	for id := range 4 {
		s.call(id)
		assert.Equal(t, doneLine(id), s.next())
	}
	type counted struct {
		run        *uuid.UUID
		occurrence int32
	}
	begins := f.sent("begin")
	got, ids := make([]counted, 0, len(begins)), make([]string, 0, len(begins))
	for _, sent := range begins {
		var begin beginRequest
		require.NoError(t, json.Unmarshal(sent.body, &begin))
		got, ids = append(got, counted{begin.OccurrenceRunId, begin.Occurrence}), append(ids, begin.ClientCallId)
	}
	assert.Equal(t, []counted{{nil, 1}, {&first, 2}, {&first, 3}, {&second, 1}, {&second, 2}}, got)
	assert.Equal(t, ids[2], ids[3])
	assert.Len(t, server.received(methodToolsCall), 4)
	requireSent[completeRequest](t, f, "complete", 4)
	assert.Equal(t, "/v1/runs/"+second.String()+"/calls/4:complete", f.sent("complete")[2].path)
}

// A server that gives a call another run each time does not hold the call for ever.
func TestTheRunChangesWithoutEnd(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	f.answer = func(op string, _ int, w http.ResponseWriter) bool {
		if op != "begin" {
			return false
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = fmt.Fprintf(w, `{"code":"run_changed","message":"The test says so.","run_id":%q}`, uuid.New())
		return true
	}
	s := startShim(t, f, server.URL)
	s.call(1)
	assert.Contains(t, s.nextToolError(1), "This call did not run, because Continua did not record it: The test says so.")
	assert.Empty(t, server.received(methodToolsCall))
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

	// The next one is a new call in the place of the abandoned one.
	s.call(4)
	assert.Equal(t, doneLine(4), s.next())
	var next beginRequest
	begins := f.sent("begin")
	require.NoError(t, json.Unmarshal(begins[len(begins)-1].body, &next))
	assert.NotEqual(t, abandoned.ClientCallId, next.ClientCallId)
	assert.Equal(t, int32(2), next.Occurrence)
	s.end()
	assert.Len(t, server.received(methodToolsCall), 2)
	assert.Empty(t, server.received(methodCancelled), "the server does not know the cancelled call")
}

// Continua can give the call of a later pass the recorded step of an earlier one, and the
// shim can lose that answer. The next identical call gets it, and does not run again.
func TestTheNextCallTakesOverABeginWithoutAnAnswer(t *testing.T) {
	const recorded = `{"content":[{"type":"text","text":"recorded"}]}`
	tests := []struct {
		name string
		// lose loses the answers until the agent calls again.
		lose func(w http.ResponseWriter, held chan struct{})
		// cancel makes the agent cancel the first call.
		cancel bool
	}{
		{"the connection breaks", func(http.ResponseWriter, chan struct{}) { panic(http.ErrAbortHandler) }, false},
		{"continua answers 500", func(w http.ResponseWriter, _ chan struct{}) {
			apiFailure(w, http.StatusInternalServerError, "internal_error")
		}, false},
		{"continua hangs", func(_ http.ResponseWriter, held chan struct{}) { <-held }, false},
		{"the agent cancels the call", func(_ http.ResponseWriter, held chan struct{}) { <-held }, true},
	}
	for _, tt := range tests {
		for _, failOpen := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, fail open %t", tt.name, failOpen), func(t *testing.T) {
				t.Parallel()
				f, server := newFakeContinua(t), newDoneServer(t)
				held := make(chan struct{})
				f.answer = func(op string, n int, w http.ResponseWriter) bool {
					if op != "begin" {
						return false
					}
					var begin beginRequest
					require.NoError(t, json.Unmarshal(f.sent("begin")[n-1].body, &begin))
					if *begin.JsonrpcId != "2" {
						// Also the begins that the shim sends in the background for the first
						// call lose their answers: the second call takes the begin over.
						tt.lose(w, held)
						return true
					}
					_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":1,"action":"replay","result":%s}`, f.run, recorded)
					return true
				}
				s := startShim(t, f, server.URL, func(cfg *Config) { cfg.BeginWait, cfg.FailOpen = 300*time.Millisecond, failOpen })
				s.call(1)
				if tt.cancel {
					require.Eventually(t, func() bool { return len(f.sent("begin")) > 0 }, testTimeout, time.Millisecond)
					s.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
					s.send(`{"jsonrpc":"2.0","id":9,"method":"ping"}`)
					assert.Equal(t, doneLine(9), s.next(), "a cancelled call has no answer")
				} else {
					assert.Contains(t, s.nextToolError(1), "This call was not sent to the MCP server")
				}
				close(held)
				s.call(2)
				assert.Equal(t, `{"jsonrpc":"2.0","id":2,"result":`+recorded+`}`, s.next())
				s.end()
				var first beginRequest
				require.NoError(t, json.Unmarshal(f.sent("begin")[0].body, &first))
				for _, sent := range f.sent("begin") {
					var begin beginRequest
					require.NoError(t, json.Unmarshal(sent.body, &begin))
					assert.Equal(t, first.ClientCallId, begin.ClientCallId)
					assert.Equal(t, int32(1), begin.Occurrence)
				}
				assert.Empty(t, server.received(methodToolsCall))
				assert.Empty(t, f.sent("abandon"), "a recorded step has nothing to abandon")
			})
		}
	}
}

// Continua can refuse a call. The call does not run, and the model reads why. --fail-open
// is for a continua that is not there, so it changes nothing.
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
		{"too large, fail open", http.StatusRequestEntityTooLarge, "payload_too_large", true, refused + "payload_too_large."},
		{"invalid, fail open", http.StatusBadRequest, "invalid_request", true, refused + "invalid_request."},
		{"no token, fail open", http.StatusUnauthorized, "unauthorized", true, refused + "unauthorized."},
		{"no run, fail open", http.StatusNotFound, "not_found", true, refused + "not_found."},
		{"no engine, fail open", http.StatusNotImplemented, "engine_unavailable", true, refused + "engine_unavailable."},
		{"not attached, fail open", http.StatusConflict, "executor_not_attached", true, refused + "executor_not_attached."},
		{"busy, fail open", http.StatusServiceUnavailable, "engine_busy", true, "The test says engine_busy."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			f.answer = func(op string, _ int, w http.ResponseWriter) bool {
				return op == "begin" && apiFailure(w, tt.status, tt.code)
			}
			s := startShim(t, f, server.URL, func(cfg *Config) { cfg.BeginWait, cfg.FailOpen = 300*time.Millisecond, tt.failOpen })
			s.call(1)
			assert.Contains(t, s.nextToolError(1), tt.want)
			assert.NotContains(t, s.log(), "unrecorded")
			assert.Empty(t, server.received(methodToolsCall))
		})
	}
}

// A continua that answers, but does not let the shim attach, is not away: --fail-open does
// not send the call.
func TestFailOpenWithoutAnAttachment(t *testing.T) {
	tests := []struct {
		scheme string
		status int
		want   string
	}{
		{"http", http.StatusUnauthorized, "The test says refused."},
		{"http", http.StatusNotImplemented, "The test says refused."},
		{"http", http.StatusServiceUnavailable, "The test says refused."},
		{"https", http.StatusOK, "Continua is not reachable"},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprint(tt.scheme, tt.status), func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			f.answer = func(op string, _ int, w http.ResponseWriter) bool {
				return op == "register" && apiFailure(w, tt.status, "refused")
			}
			s := startShim(t, f, server.URL, func(cfg *Config) {
				cfg.BeginWait, cfg.FailOpen = 300*time.Millisecond, true
				cfg.Endpoint = tt.scheme + strings.TrimPrefix(f.URL, "http")
			})
			for id := 1; id <= 2; id++ {
				s.call(id)
				assert.Contains(t, s.nextToolError(id), tt.want)
			}
			assert.Empty(t, server.received(methodToolsCall))
		})
	}
}

// When continua hangs, the calls that wait in the queue behind the first one do not each
// wait for the whole time. A long queue on a slow continua does not fail.
func TestQueuedCallsDoNotWaitOneByOne(t *testing.T) {
	const wait, n = 500 * time.Millisecond, 6
	f, server := newFakeContinua(t), newDoneServer(t)
	var hangs atomic.Bool
	held := make(chan struct{})
	f.answer = func(op string, _ int, _ http.ResponseWriter) bool {
		if op != "begin" {
			return false
		}
		if hangs.Load() {
			<-held
		}
		time.Sleep(wait / 4)
		return false
	}
	s := startShim(t, f, server.URL, func(cfg *Config) { cfg.BeginWait = wait })
	t.Cleanup(func() { close(held) })
	queue := func(first int) {
		for id := first; id < first+n; id++ {
			s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"write","arguments":{"n":%d}}}`, id, id))
		}
	}
	queue(0)
	for range n {
		assert.Contains(t, s.next(), "done")
	}
	hangs.Store(true)
	started := time.Now()
	queue(n)
	for id := n; id < 2*n; id++ {
		assert.Contains(t, s.nextToolError(id), "did not answer in time")
	}
	assert.Less(t, time.Since(started), 2*wait)
	assert.Len(t, server.received(methodToolsCall), n)
}

// A slow agent does not delay the record of a result.
func TestTheRecordDoesNotWaitForTheAgent(t *testing.T) {
	f, server := newFakeContinua(t), newDoneServer(t)
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		return op == "complete" && n == 1 && apiFailure(w, http.StatusServiceUnavailable, "engine_busy")
	}
	agent := &stuckAgent{closed: make(chan struct{})}
	s := startShim(t, f, server.URL, func(cfg *Config) { cfg.Stdout = agent })
	s.call(1)
	requireSent[completeRequest](t, f, "complete", 2)
	_ = agent.Close()
}

// stuckAgent does not read until it is closed.
type stuckAgent struct {
	once   sync.Once
	closed chan struct{}
}

func (a *stuckAgent) Write([]byte) (int, error) {
	<-a.closed
	return 0, io.ErrClosedPipe
}

func (a *stuckAgent) Close() error {
	a.once.Do(func() { close(a.closed) })
	return nil
}

// A client can stop to wait for a call and not say so, and its model makes the call again. The
// shim sends no call upstream while an equal one has no answer, and no call gets the answer of
// another one in silence (#780).
func TestAnEqualCallBeforeTheAnswer(t *testing.T) {
	const ping = `{"jsonrpc":"2.0","id":9,"method":"ping"}`
	// start returns a shim whose MCP server holds each tools/call until release is closed.
	start := func(t *testing.T, configure ...func(*Config)) (f *fakeContinua, server *mcpServer, s *scene, release chan struct{}) {
		f, release = newFakeContinua(t), make(chan struct{})
		server = newMCPServer(t, func(w http.ResponseWriter, r *http.Request, m *message) {
			if m.method == methodToolsCall {
				select {
				case <-release:
				case <-r.Context().Done():
				}
			}
			answerJSON(w, m, doneResult)
		}, nil)
		return f, server, startShim(t, f, server.URL, configure...), release
	}
	running := func(t *testing.T, server *mcpServer, n int) {
		t.Helper()
		require.Eventually(t, func() bool { return len(server.received(methodToolsCall)) == n }, testTimeout, time.Millisecond)
	}
	const before = "This call did not run: when you made it, an equal call had no answer yet"

	t.Run("the first call ends in time", func(t *testing.T) {
		t.Parallel()
		f, server, s, release := start(t)
		s.call(1)
		running(t, server, 1)
		s.call(2)
		s.call(3)
		s.send(ping)
		assert.Equal(t, doneLine(9), s.next(), "the shim has the calls")
		close(release)
		assert.Equal(t, doneLine(1), s.next())
		for range 2 {
			line := s.next()
			assert.Contains(t, line, before)
			assert.Contains(t, line, "It went to the MCP server once, and is step 1 of run "+f.run.String())
			assert.Contains(t, line, `The answer of the first call: {\"content\":[{\"type\":\"text\",\"text\":\"done\"}]}`)
			assert.Contains(t, line, `"isError":true`)
		}
		assert.Len(t, f.sent("begin"), 1)
		assert.False(t, *requireSent[completeRequest](t, f, "complete", 1).Undelivered)
		s.call(4)
		assert.Equal(t, doneLine(4), s.next(), "a call after the answer runs")
		s.call(5)
		assert.Equal(t, doneLine(5), s.next())
		assert.Len(t, server.received(methodToolsCall), 3)
	})
	t.Run("the first call does not end in time", func(t *testing.T) {
		t.Parallel()
		f, server, s, release := start(t, func(cfg *Config) { cfg.BeginWait = 200 * time.Millisecond })
		s.call(1)
		running(t, server, 1)
		s.call(2)
		text := s.nextToolError(2)
		assert.Contains(t, text, before)
		assert.Contains(t, text, "The first call has not ended")
		close(release)
		assert.Equal(t, doneLine(1), s.next())
		assert.True(t, *requireSent[completeRequest](t, f, "complete", 1).Undelivered, "continua gives the result to the next equal call")
		assert.Len(t, f.sent("begin"), 1)
	})
	t.Run("the agent cancels the first call", func(t *testing.T) {
		t.Parallel()
		f, server, s, _ := start(t)
		s.call(1)
		running(t, server, 1)
		s.call(2)
		s.send(ping)
		assert.Equal(t, doneLine(9), s.next())
		s.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
		requireSent[beginRequest](t, f, "begin", 2) // continua decides about the next call
		ends := f.sent("complete")
		require.NotEmpty(t, ends, "continua has the end of the first call before")
		assert.Contains(t, string(ends[0].body), `"outcome_unknown":true`)
	})
	t.Run("the agent cancels the call that waits", func(t *testing.T) {
		t.Parallel()
		f, _, s, release := start(t)
		s.call(1)
		s.call(2)
		s.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`)
		s.send(ping)
		assert.Equal(t, doneLine(9), s.next())
		close(release)
		assert.Equal(t, doneLine(1), s.next(), "the cancelled call has no answer")
		s.end()
		assert.Len(t, f.sent("begin"), 1)
	})
	t.Run("the first call gets a recorded result", func(t *testing.T) {
		t.Parallel()
		f, server := newFakeContinua(t), newDoneServer(t)
		held, release := make(chan struct{}), make(chan struct{})
		f.answer = func(op string, _ int, w http.ResponseWriter) bool {
			if op != "begin" {
				return false
			}
			close(held)
			<-release
			_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":1,"action":"replay","result":%s}`, f.run, doneResult)
			return true
		}
		s := startShim(t, f, server.URL)
		s.call(1)
		<-held
		s.call(2)
		s.send(ping)
		assert.Equal(t, doneLine(9), s.next())
		close(release)
		assert.Equal(t, doneLine(1), s.next())
		assert.Contains(t, s.nextToolError(2), `The answer of the first call: `+doneResult)
		assert.Empty(t, server.received(methodToolsCall))
	})
	// The next equal call cannot get a result that continua does not have (FailOpen), so the text
	// must not ask the model to make it.
	t.Run("the first call has no record", func(t *testing.T) {
		t.Parallel()
		gone := httptest.NewServer(http.NotFoundHandler())
		gone.Close()
		_, server, s, release := start(t, func(cfg *Config) {
			cfg.FailOpen, cfg.Endpoint, cfg.BeginWait = true, gone.URL, 300*time.Millisecond
		})
		s.call(1)
		running(t, server, 1)
		s.call(2)
		text := s.nextToolError(2)
		assert.Contains(t, text, "The first call has not ended")
		assert.Contains(t, text, "Continua has no record of the first call, so the same call made again runs again. Do not make it again")
		assert.Contains(t, text, "ask the user")
		assert.NotContains(t, text, "you get its result")
		s.call(3)
		s.send(ping)
		assert.Equal(t, doneLine(9), s.next())
		close(release)
		assert.Equal(t, doneLine(1), s.next())
		text = s.nextToolError(3)
		assert.Contains(t, text, "It went to the MCP server once, and Continua has no record of it.")
		assert.Contains(t, text, "The answer of the first call: "+doneResult)
		assert.Len(t, server.received(methodToolsCall), 1)
	})
	t.Run("the first call has no answer to its begin", func(t *testing.T) {
		t.Parallel()
		for failOpen, want := range map[bool]string{
			false: "Make the same call again later: after the end of the first call, you get its result.",
			true:  "Continua may get no record of the first call, and then the same call made again runs again. Do not make it again",
		} {
			c := &call{ended: make(chan struct{})}
			assert.Contains(t, c.denyEqual(failOpen), want)
			assert.True(t, c.wasRepeated())
		}
	})
	t.Run("the first call does not run", func(t *testing.T) {
		t.Parallel()
		down := httptest.NewServer(http.NotFoundHandler())
		down.Close()
		for name, tt := range map[string]struct{ server, begin, want string }{
			"it does not reach the server": {down.URL, `{"run_id":%q,"seq":1,"action":"execute"}`, "it did not reach the MCP server"},
			"continua denies it":           {newDoneServer(t).URL, `{"run_id":%q,"seq":1,"action":"deny","reason":"Not now."}`, "Not now."},
			"it waits on a gate":           {newDoneServer(t).URL, `{"run_id":%q,"seq":1,"action":"wait","hold_for_ms":0,"gate":{"kind":"approval"}}`, "Paused for human approval"},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				f, held, release := newFakeContinua(t), make(chan struct{}), make(chan struct{})
				f.answer = func(op string, _ int, w http.ResponseWriter) bool {
					if op != "begin" {
						return false
					}
					close(held)
					<-release
					_, _ = fmt.Fprintf(w, tt.begin, f.run)
					return true
				}
				s := startShim(t, f, tt.server)
				s.call(1)
				<-held
				s.call(2)
				s.send(ping)
				assert.Contains(t, s.next(), `"id":9`, "the shim has the call")
				close(release)
				assert.Contains(t, s.nextToolError(1), tt.want)
				text := s.nextToolError(2)
				assert.Contains(t, text, "The first call has ended and did not run. Do what its answer says: ")
				assert.Contains(t, text, tt.want)
				assert.NotContains(t, text, "went to the MCP server")
				assert.NotContains(t, text, "second time")
				assert.Len(t, f.sent("begin"), 1)
			})
		}
	})
	t.Run("the session ends", func(t *testing.T) {
		t.Parallel()
		f, server, s, release := start(t)
		s.call(1)
		running(t, server, 1)
		s.call(2)
		s.send(ping)
		assert.Equal(t, doneLine(9), s.next())
		require.NoError(t, s.in.Close())
		assert.Equal(t, "This call did not run, because the agent ended first.", s.nextToolError(2))
		close(release)
		assert.Equal(t, doneLine(1), s.next())
		<-s.ended
		assert.True(t, *requireSent[completeRequest](t, f, "complete", 1).Undelivered)
		assert.Len(t, f.sent("begin"), 1)
		assert.Len(t, server.received(methodToolsCall), 1)
	})
	t.Run("reads at the same time", func(t *testing.T) {
		t.Parallel()
		_, server, s, release := start(t)
		for id, path := range []string{"a", "b", "a"} {
			s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"read_file","arguments":{"path":%q}}}`, id, path))
		}
		running(t, server, 2) // a and b
		s.send(ping)
		assert.Equal(t, doneLine(9), s.next())
		close(release)
		answers := []string{s.next(), s.next(), s.next()}
		assert.Contains(t, answers, doneLine(0))
		assert.Contains(t, answers, doneLine(1))
		denied := slices.IndexFunc(answers, func(line string) bool { return strings.Contains(line, before) })
		require.GreaterOrEqual(t, denied, 0, "the shim does not know a read, so the equal one does not run")
		assert.Contains(t, answers[denied], "done", "it has the answer of the first one")
		assert.Len(t, server.received(methodToolsCall), 2)
	})
	t.Run("the calls name two runs", func(t *testing.T) {
		t.Parallel()
		_, server, s, release := start(t)
		for id := 1; id <= 2; id++ {
			s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"write","arguments":{"n":1},"_meta":{"baggage":"continua.run=%s"}}}`, id, uuid.New()))
		}
		running(t, server, 2)
		close(release)
		s.next()
		s.next()
	})
	t.Run("a long answer is cut off", func(t *testing.T) {
		t.Parallel()
		c := &call{source: fromRecord, answer: []byte(`{"jsonrpc":"2.0","id":1,"result":"` + strings.Repeat("é", maxShownAnswer) + `"}`)}
		text := c.denyEqual(false)
		assert.True(t, strings.HasSuffix(text, "é (cut off)"), "%q", text[len(text)-20:])
		assert.Less(t, len(text), maxShownAnswer+500)
	})
}

// An id is the same request in another notation: some MCP servers decode and encode it.
func TestIDsCompareByValue(t *testing.T) {
	answers := map[string]string{"1.0": "1", "1e2": "100", "7": "7.0", `"\u00e9"`: `"é"`}
	f := newFakeContinua(t)
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, answers[string(m.id)], doneResult)
	}, nil)
	s := startShim(t, f, server.URL)
	for id, answered := range answers {
		s.send(`{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"write","arguments":{"id":` + id + `}}}`)
		assert.Equal(t, `{"jsonrpc":"2.0","id":`+answered+`,"result":`+doneResult+`}`, s.next())
	}
	requireSent[completeRequest](t, f, "complete", len(answers))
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
	assert.Contains(t, s.nextToolError(1), "This call ran before, in this run or in the run that it replays, and does not run again.")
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

// The shim cannot see a tools/call in a line that is not JSON for it, and an MCP server may
// read more than JSON. So such a line does not pass.
func TestLinesThatAreNotJSON(t *testing.T) {
	call := func(args string) string {
		return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"write","arguments":` + args + `}}`
	}
	tests := map[string]string{
		"NaN":            call(`{"x":NaN}`),
		"Infinity":       call(`{"x":-Infinity}`),
		"deep nesting":   call(strings.Repeat("[", 10001) + strings.Repeat("]", 10001)),
		"a raw tab":      call("{\"x\":\"a\tb\"}"),
		"trailing comma": call(`{"x":1,}`),
		"BOM":            "\xef\xbb\xbf" + call(`{}`),
		"two objects":    `{"jsonrpc":"2.0","method":"notifications/x"}` + call(`{}`),
		"a bad batch":    "[" + call(`{"x":NaN}`) + "]",
		"text":           "this is not JSON",
	}
	f, server := newFakeContinua(t), newDoneServer(t)
	s := startShim(t, f, server.URL)
	for name, line := range tests {
		s.send(line)
		assert.JSONEq(t, `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"This line is not valid JSON, so Continua did not pass it on."}}`,
			s.next(), name)
	}
	for _, batch := range []string{"[[" + call(`{}`) + "]]", `[{"jsonrpc":"2.0","id":null},[]]`} {
		s.send(batch)
		assert.Contains(t, s.next(), `"id":null,"error":{"code":-32600,"message":"Continua cannot pass this JSON-RPC batch`, batch)
	}
	s.send("")
	s.send(" \t\r")
	s.send(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	assert.Equal(t, doneLine(2), s.next())
	assert.Equal(t, len(tests), strings.Count(s.log(), "a line of the agent is not valid JSON"), "no request has the id null, so the log has it too")
	server.mu.Lock()
	defer server.mu.Unlock()
	assert.Len(t, server.got, 1, "also an empty line is no message")
	assert.Empty(t, f.sent("begin"))
}

// An MCP server can answer with a line that is not valid JSON. The agent gets it, and
// the outcome of its call is unknown at once, so the shim does not wait for another answer.
func TestAnswersThatAreNotJSON(t *testing.T) {
	answers := []string{
		`{"jsonrpc":"2.0","id":1,"result":{"content":[],"structuredContent":{"id":7,"mean":NaN}}}`,
		`{"result":{"content":[],"structuredContent":{"id":7,"max":[-Infinity,"\"}"]}},"id":1.0,"jsonrpc":"2.0"}`,
		"{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"content\":[{\"type\":\"text\",\"text\":\"a\tb\"}]}}",
		"{\n\"jsonrpc\": \"2.0\", \"id\": 1,\r\n\"result\": {\"mean\": NaN}\n}",
		`{"jsonrpc":"2.0","id":1,"result":` + strings.Repeat("[", 10001) + strings.Repeat("]", 10001) + `}`,
		`{"jsonrpc":"2.0","id":1}`,
	}
	for _, mediaType := range []string{"application/json", "text/event-stream"} {
		for _, answer := range answers {
			body := answer
			if mediaType == "text/event-stream" {
				body = "data: " + strings.NewReplacer("\r\n", "\ndata: ", "\n", "\ndata: ").Replace(answer) + "\n\n"
			}
			f := newFakeContinua(t)
			server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, _ *message) {
				w.Header().Set("Content-Type", mediaType)
				_, _ = io.WriteString(w, body)
			}, nil)
			s := startShim(t, f, server.URL)
			s.call(1)
			assert.Equal(t, strings.NewReplacer("\r\n", " ", "\n", " ").Replace(answer), s.next())
			end := requireSent[completeRequest](t, f, "complete", 1)
			assert.True(t, *end.OutcomeUnknown)
			assert.Nil(t, end.Result)
			assert.Contains(t, *end.Error, "it is not a valid JSON-RPC response. The call may have run.")
			started := time.Now()
			assert.Contains(t, s.log(), "the answer to a call of toy/write is not a valid JSON-RPC response")
			assert.Less(t, time.Since(started), 5*time.Second, "the shim waits for no other answer")
		}
	}
}

// Text with the id of a call is no answer to the call, also when it is JSON, and the shim
// waits for the answer. Only an answer names JSON-RPC at its top.
func TestTextIsNoAnswer(t *testing.T) {
	texts := []string{
		`INFO loaded user {"id": 1, "name": "ann"}`,
		`DEBUG sending {"jsonrpc":"2.0","id":1,"result":{"content":[]}}`,
		`{"level":"info","id":1}`,
		`{"level":"error","id":1,"error":"no such user"}`,
		`{"level":"info","id":1,"mean":NaN,"sent":{"jsonrpc":"2.0"}}`,
		`{"level":"info"} {"jsonrpc":"2.0","id":1,"result":{}}`,
		`b"}]},"jsonrpc":"2.0","id":1}`,
	}
	f := newFakeContinua(t)
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		events(w, "data: "+strings.Join(texts, "\n\ndata: ")+"\n\ndata: "+responseText(m, doneResult)+"\n\n")
	}, nil)
	s := startShim(t, f, server.URL)
	s.call(1)
	for _, text := range texts {
		assert.Equal(t, text, s.next())
	}
	assert.Equal(t, doneLine(1), s.next())
	end := requireSent[map[string]json.RawMessage](t, f, "complete", 1)
	assert.NotContains(t, end, "outcome_unknown")
	assert.Equal(t, doneResult, string(end["result"]))
	assert.Empty(t, s.log())
}

// A request of the MCP server that is not valid JSON can have the id of a call. It is no
// answer to the call.
func TestLooseMessages(t *testing.T) {
	tests := map[string]message{
		`{"jsonrpc":"2.0","id":1,"method":"sampling/createMessage","params":{"temperature":NaN}}`: {jsonrpc: true, id: json.RawMessage("1"), method: "sampling/createMessage"},
		`{"jsonrpc":"2.0","id":1,"result":NaN} {"id":2}`:                                          {jsonrpc: true, id: json.RawMessage("1")},
		`{"result":{"jsonrpc":"2.0"},"id":1,"n":NaN}`:                                             {id: json.RawMessage("1")},
		`{"params":{"id":1,"method":"x","n":NaN}}`:                                                {},
		`{"id":NaN}`:              {},
		`{"id":{"a":NaN}}`:        {},
		`{"id":"a\"b","n":NaN}`:   {id: json.RawMessage(`"a\"b"`)},
		`{"id":null,"n":NaN}`:     {},
		`{"a":"\"id\":1","n":NaN`: {},
		`"id":1`:                  {},
		`{"id":`:                  {},
		`:`:                       {},
		`Server "id": 1 started`:  {},
	}
	for line, want := range tests {
		want.line = []byte(line)
		assert.Equal(t, want, parseMessage([]byte(line)), line)
	}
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

// The end of the shim waits for the results of calls, not for the catalog.
func TestTheCatalogDoesNotDelayTheEnd(t *testing.T) {
	f, server := newFakeContinua(t), newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		answerJSON(w, m, `{"tools":[]}`)
	}, nil)
	f.answer = func(op string, _ int, w http.ResponseWriter) bool {
		return op == "catalog" && apiFailure(w, http.StatusServiceUnavailable, "engine_busy")
	}
	run := uuid.New()
	s := startShim(t, f, server.URL, func(cfg *Config) { cfg.RunID = &run })
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	s.next()
	started := time.Now()
	s.end()
	assert.Less(t, time.Since(started), 5*time.Second)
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

// Continua finds the run of each call. A shim with a run id names the run when it registers:
// the trace context of a call comes before it, so continua decides then too.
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
	assert.Equal(t, "/v1/calls:resolve", bound.sent("begin")[0].path)
	executor := requireSent[contract.ExecutorRegisterRequest](t, bound, "register", 1)
	assert.Equal(t, run, *executor.RunId)
	assert.Empty(t, executor.PidChain, "it needs no process to find its run")
}

// Continua gets no secret of the command or of the URL, and a hash that changes with it.
func TestExecutorHasNoSecrets(t *testing.T) {
	executor := func(cfg *Config) *contract.ExecutorRegisterRequest {
		cfg.Server = "toy"
		e, _, err := newExecutor(cfg)
		require.NoError(t, err)
		return e
	}
	argv := []string{"npx", "server", "--api-key", "hunter2", "--token=t0psecret", "--port", "80"}
	one := executor(&Config{Argv: argv})
	assert.Equal(t, []string{"npx", "server", "--api-key", "[HIDDEN]", "--token=[HIDDEN]", "--port", "80"}, *one.UpstreamArgv)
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
	_, _, err := newExecutor(&Config{URL: "https://u:pw@x:port/"})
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
	for id := 2; id <= 3; id++ {
		s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"write","arguments":{"n":%d}}}`, id, id))
	}
	<-begun
	require.NoError(t, s.in.Close())
	select {
	case <-f.detached:
	case <-time.After(testTimeout):
		require.FailNow(t, "the shim stays attached after the end of the agent")
	}
	for id := 2; id <= 3; id++ {
		assert.Equal(t, "This call did not run, because the agent ended first.", s.nextToolError(id))
	}
	// The begin of call 2 has no answer yet, and no begin can get one now.
	withdrawn := requireSent[withdrawRequest](t, f, "withdraw", 1)
	second := requireSent[beginRequest](t, f, "begin", 2)
	assert.Equal(t, withdrawRequest{ExecutorId: second.ExecutorId, ClientCallId: second.ClientCallId}, withdrawn)
	close(answerBegin)
	close(release)
	assert.Equal(t, doneLine(1), s.next())
	<-s.ended
	end := requireSent[completeRequest](t, f, "complete", 1)
	assert.NotNil(t, end.Result)
	assert.True(t, *end.Undelivered)
	assert.Empty(t, f.sent("abandon"))
	assert.Len(t, f.sent("begin"), 2, "a call after the end of the attachment has no begin")
	assert.Len(t, server.received(methodToolsCall), 1)
}

// Continua learns that the agent did not get a result, because it can make the call again in
// another session (#584).
func TestAResultThatTheAgentDoesNotGet(t *testing.T) {
	const (
		cancel = `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`
		ping   = `{"jsonrpc":"2.0","id":9,"method":"ping"}`
	)
	// hold answers each request of op, and lets the test act while the first one waits.
	hold := func(f *fakeContinua, op, answer string) (held, release chan struct{}) {
		held, release = make(chan struct{}), make(chan struct{})
		f.answer = func(got string, n int, w http.ResponseWriter) bool {
			if got != op {
				return false
			}
			if n == 1 {
				close(held)
				<-release
			}
			_, _ = fmt.Fprintf(w, answer, f.run)
			return true
		}
		return held, release
	}
	const recorded = `{"run_id":%q,"seq":1,"action":"replay","result":` + doneResult + `}`
	// replays answers each begin with a recorded result, and holds the first one until release.
	// complete answers the give backs in place of the fake when it returns true.
	replays := func(f *fakeContinua, complete func(n int, w http.ResponseWriter) bool) (held, release chan struct{}) {
		held, release = make(chan struct{}), make(chan struct{})
		f.answer = func(op string, n int, w http.ResponseWriter) bool {
			switch op {
			case "begin":
				if n == 1 {
					close(held)
					<-release
				}
				_, _ = fmt.Fprintf(w, recorded, f.run)
				return true
			case "complete":
				return complete(n, w)
			}
			return false
		}
		return held, release
	}
	// cancelled makes call 1, and cancels it while continua holds its begin.
	cancelled := func(s *scene, held chan struct{}) {
		s.call(1)
		<-held
		s.send(cancel)
		s.send(ping)
		assert.Equal(t, doneLine(9), s.next())
	}

	t.Run("the session ends before the answer", func(t *testing.T) {
		t.Parallel()
		f := newFakeContinua(t)
		held, release := hold(f, "complete", "{}%.0s")
		s := startShim(t, f, newDoneServer(t).URL)
		s.call(1)
		<-held
		require.NoError(t, s.in.Close())
		<-f.detached
		close(release)
		again := requireSent[completeRequest](t, f, "complete", 2)
		assert.True(t, *again.Undelivered)
		assert.NotNil(t, again.Result)
	})
	// The agent cancels a call while its result goes to continua. Continua hears of the cancel at
	// once, and after that the result counts as one that the agent did not get. The next equal call
	// of the session waits for that (#801).
	t.Run("the agent cancels before continua has the result", func(t *testing.T) {
		t.Parallel()
		f := newFakeContinua(t)
		held, release := hold(f, "complete", "{}%.0s")
		s := startShim(t, f, newDoneServer(t).URL)
		s.call(1)
		<-held
		s.send(cancel)
		assert.True(t, *requireSent[completeRequest](t, f, "cancelled", 1).Undelivered)
		s.call(2)
		assert.Never(t, func() bool { return len(f.sent("begin")) > 1 }, 100*time.Millisecond, time.Millisecond)
		close(release)
		requireSent[beginRequest](t, f, "begin", 2)
		again := f.sent("complete")[1]
		var end completeRequest
		require.NoError(t, json.Unmarshal(again.body, &end))
		assert.True(t, *end.Undelivered)
		assert.NotNil(t, end.Result)
	})
	// The recorded outcome of a call can be an error. It goes back as a recorded result does, and
	// continua hears when the agent has it (#802).
	t.Run("the agent cancels a call with a recorded error", func(t *testing.T) {
		t.Parallel()
		f := newFakeContinua(t)
		held, release := hold(f, "begin", `{"run_id":%q,"seq":1,"action":"deny","reason":"The write is refused.","recorded":true}`)
		server := newDoneServer(t)
		s := startShim(t, f, server.URL)
		cancelled(s, held)
		close(release)
		given := requireSent[completeRequest](t, f, "complete", 1)
		assert.True(t, *given.Undelivered)
		s.call(2)
		assert.Contains(t, s.nextToolError(2), "The write is refused.")
		read := requireSent[completeRequest](t, f, "complete", 2)
		assert.False(t, *read.Undelivered)
		assert.NotEqual(t, given.ClientCallId, read.ClientCallId)
		s.end()
		assert.Empty(t, server.received(methodToolsCall))
	})
	// The answer to the begin of a cancelled call is a recorded result, and the session goes on.
	// The result goes back at once, so that an equal call of another session gets it (#742). The
	// next equal call of this session gets it too, after continua has it back.
	t.Run("the session goes on after a cancelled call", func(t *testing.T) {
		t.Parallel()
		f := newFakeContinua(t)
		backHeld, releaseBack := make(chan struct{}), make(chan struct{})
		held, release := replays(f, func(n int, _ http.ResponseWriter) bool {
			if n == 1 {
				close(backHeld)
				<-releaseBack
			}
			return false
		})
		server := newDoneServer(t)
		s := startShim(t, f, server.URL)
		cancelled(s, held)
		close(release)
		<-backHeld
		s.call(2)
		assert.Never(t, func() bool { return len(f.sent("begin")) > 1 }, 100*time.Millisecond, time.Millisecond,
			"the next call has no begin until continua has the result back")
		given := requireSent[completeRequest](t, f, "complete", 1)
		close(releaseBack)
		assert.Equal(t, `{"jsonrpc":"2.0","id":2,"result":`+doneResult+`}`, s.next())
		again := requireSent[beginRequest](t, f, "begin", 2)
		var first beginRequest
		require.NoError(t, json.Unmarshal(f.sent("begin")[0].body, &first))
		assert.True(t, *given.Undelivered)
		assert.Equal(t, first.ClientCallId, given.ClientCallId)
		assert.NotEqual(t, first.ClientCallId, again.ClientCallId, "the old id has the answer that the agent did not get")
		s.end()
		assert.Empty(t, server.received(methodToolsCall))
		read := requireSent[completeRequest](t, f, "complete", 2)
		assert.Equal(t, again.ClientCallId, read.ClientCallId)
		assert.False(t, *read.Undelivered, "the agent got the result of the second call")
		assert.Len(t, f.sent("complete"), 2)
		assert.Empty(t, f.sent("withdraw"))
	})
	t.Run("continua does not take the result back in time", func(t *testing.T) {
		t.Parallel()
		f := newFakeContinua(t)
		var refuse, returned atomic.Bool
		refuse.Store(true)
		held, release := replays(f, func(_ int, w http.ResponseWriter) bool {
			if refuse.Load() {
				return apiFailure(w, http.StatusServiceUnavailable, "unavailable")
			}
			returned.Store(true)
			return false
		})
		s := startShim(t, f, newDoneServer(t).URL, func(cfg *Config) { cfg.BeginWait = 300 * time.Millisecond })
		cancelled(s, held)
		close(release)
		requireSent[completeRequest](t, f, "complete", 1)
		begins := len(f.sent("begin"))
		s.call(2)
		assert.Contains(t, s.nextToolError(2), "Continua did not take back in time the recorded result")
		assert.Len(t, f.sent("begin"), begins, "the call has no begin")
		refuse.Store(false)
		require.Eventually(t, returned.Load, testTimeout, time.Millisecond)
		s.call(3)
		assert.Equal(t, `{"jsonrpc":"2.0","id":3,"result":`+doneResult+`}`, s.next())
		assert.Len(t, f.sent("begin"), begins+1)
	})
	t.Run("continua refuses the result", func(t *testing.T) {
		t.Parallel()
		f := newFakeContinua(t)
		held, release := replays(f, func(_ int, w http.ResponseWriter) bool {
			return apiFailure(w, http.StatusConflict, "step_not_held")
		})
		s := startShim(t, f, newDoneServer(t).URL)
		cancelled(s, held)
		close(release)
		requireSent[completeRequest](t, f, "complete", 1)
		s.call(2)
		assert.Equal(t, `{"jsonrpc":"2.0","id":2,"result":`+doneResult+`}`, s.next())
		begins := f.sent("begin")
		var first, again beginRequest
		require.NoError(t, json.Unmarshal(begins[0].body, &first))
		require.NoError(t, json.Unmarshal(begins[len(begins)-1].body, &again))
		assert.Equal(t, first.ClientCallId, again.ClientCallId, "the call gets the answer to the old id")
		assert.Contains(t, s.log(), "continua does not know that the agent did not get a result of toy")
	})
	// After the end of the session the shim does not wait for the answer of the begin on its way, and withdraws the call: the
	// answer can be lost or late, and continua gives back the recorded result.
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprintf("the session ends without the answer, cancelled %t", cancelled), func(t *testing.T) {
			t.Parallel()
			f := newFakeContinua(t)
			held, release := hold(f, "begin", recorded)
			s := startShim(t, f, newDoneServer(t).URL)
			s.call(1)
			<-held
			if cancelled {
				s.send(cancel)
				s.send(ping)
				assert.Equal(t, doneLine(9), s.next())
			}
			require.NoError(t, s.in.Close())
			<-f.detached
			withdrawn := requireSent[withdrawRequest](t, f, "withdraw", 1)
			begin := requireSent[beginRequest](t, f, "begin", 1)
			assert.Equal(t, withdrawRequest{ExecutorId: begin.ExecutorId, ClientCallId: begin.ClientCallId}, withdrawn)
			close(release)
			<-s.ended
			assert.Empty(t, f.sent("complete"))
			assert.Len(t, f.sent("withdraw"), 1)
		})
	}
}

// The agent can have wanted a new call, so it sees that a result is recorded.
func TestARecordedResultSaysSo(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ result, want string }{
		{
			`{"content":[{"type":"text","text":"<done>"}],"structuredContent":{"id":12345678901234567890}}`,
			`{"content":[{"type":"text","text":"<done>"},{"type":"text","text":"Continua: It is recorded."}],"structuredContent":{"id":12345678901234567890}}`,
		},
		{`{}`, `{"content":[{"type":"text","text":"Continua: It is recorded."}]}`},
		{`"no tool result"`, `"no tool result"`},
	} {
		f := newFakeContinua(t)
		f.answer = func(op string, _ int, w http.ResponseWriter) bool {
			if op == "begin" {
				_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":1,"action":"replay","reason":"It is recorded.","result":%s}`, f.run, tt.result)
			}
			return op == "begin"
		}
		server := newDoneServer(t)
		s := startShim(t, f, server.URL)
		s.call(1)
		line := s.next()
		assert.JSONEq(t, `{"jsonrpc":"2.0","id":1,"result":`+tt.want+`}`, line)
		if strings.Contains(tt.want, "12345678901234567890") {
			assert.Contains(t, line, "12345678901234567890")
		}
		s.end()
		assert.Empty(t, server.received(methodToolsCall))
		read := requireSent[completeRequest](t, f, "complete", 1)
		assert.False(t, *read.Undelivered, "continua learns that the agent has the result (#745)")
		assert.Nil(t, read.Result)
		assert.Len(t, f.sent("complete"), 1)
	}
}

// A shim on a replay run answers tools/list with the tools of the recording. A run that does
// not replay, and the next page of a list, get the tools of the upstream.
func TestAReplayListsTheRecordedTools(t *testing.T) {
	f := newFakeContinua(t)
	recorded := `{"tools":[{"name":"recorded","n":1e400}]}`
	var replaying atomic.Bool
	replaying.Store(true)
	f.answer = func(op string, _ int, w http.ResponseWriter) bool {
		if op != "recorded tools" || !replaying.Load() {
			return false
		}
		_, _ = io.WriteString(w, recorded)
		return true
	}
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		answerJSON(w, m, `{"tools":[{"name":"live"}]}`)
	}, nil)
	run := uuid.New()
	s := startShim(t, f, server.URL, func(cfg *Config) { cfg.RunID = &run })
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	answer := s.next()
	assert.Equal(t, `{"jsonrpc":"2.0","id":1,"result":`+recorded+`}`, answer, "the numbers keep their digits")
	sent := f.sent("recorded tools")
	require.Len(t, sent, 1)
	assert.Equal(t, "/v1/runs/"+run.String()+"/tool-catalogs/toy", sent[0].path)

	for id, params := range map[int]string{2: `{"cursor":"2"}`, 3: `{"cursor":2}`, 4: `{"cursor":{}}`} {
		s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/list","params":%s}`, id, params))
		assert.Contains(t, s.next(), `"live"`, "a page after the first, or a cursor that is no string: %s", params)
	}
	replaying.Store(false)
	s.send(`{"jsonrpc":"2.0","id":5,"method":"tools/list"}`)
	assert.Contains(t, s.next(), `"live"`)
	s.send(`{"jsonrpc":"2.0","id":6,"method":"tools/list"}`)
	assert.Contains(t, s.next(), `"live"`)
	assert.Len(t, f.sent("recorded tools"), 2, "a run that does not replay never starts to")
}

// A shim that continua finds the run for knows it after its first call.
func TestAResolvedReplayListsTheRecordedTools(t *testing.T) {
	f := newFakeContinua(t)
	f.answer = func(op string, _ int, w http.ResponseWriter) bool {
		if op != "recorded tools" {
			return false
		}
		_, _ = io.WriteString(w, `{"tools":[{"name":"recorded"}]}`)
		return true
	}
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		if m.method == methodToolsList {
			answerJSON(w, m, `{"tools":[{"name":"live"}]}`)
			return
		}
		answerJSON(w, m, doneResult)
	}, nil)
	s := startShim(t, f, server.URL)
	s.send(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	assert.Contains(t, s.next(), `"live"`, "no run before the first call")
	s.call(2)
	s.next()
	s.send(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	assert.Contains(t, s.next(), `"recorded"`)
	sent := f.sent("recorded tools")
	require.Len(t, sent, 1)
	assert.Equal(t, "/v1/runs/"+f.run.String()+"/tool-catalogs/toy", sent[0].path)
}

// The shim forgets each call after its end: also one that the agent cancelled and whose result
// came later, and one whose answer the agent can still have refused with a cancellation.
func TestTheShimForgetsItsCalls(t *testing.T) {
	f := newFakeContinua(t)
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
		if m.method == methodToolsCall {
			time.Sleep(50 * time.Millisecond)
		}
		answerJSON(w, m, doneResult)
	}, nil)
	stderr, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	require.NoError(t, err)
	defer func() { _ = stderr.Close() }()
	outRead, outWrite := io.Pipe()
	go func() { _, _ = io.Copy(io.Discard, outRead) }()
	cfg := &Config{Server: "toy", URL: server.URL, Header: http.Header{}, Continua: Continua{Endpoint: f.URL}, Stderr: stderr}
	executor, passID, err := newExecutor(cfg)
	require.NoError(t, err)
	s := newShim(cfg, newLogger(stderr, ""), executor, passID)
	s.upstream = newRemote(s, server.URL, cfg.Header)
	output := newAgentOutput(outWrite, s.detach)
	s.agent = output
	go output.run()
	s.startLink()
	defer s.linked.Wait()
	defer s.stop()

	s.fromAgent([]byte(initializeLine + "\n"))
	require.Eventually(t, func() bool { return len(server.received(methodInitialize)) == 1 }, testTimeout, time.Millisecond)
	for id := 1; id <= 20; id++ {
		s.fromAgent(fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"write","arguments":{"n":%d}}}`+"\n", id, id))
	}
	require.Eventually(t, func() bool { return len(server.received(methodToolsCall)) == 20 }, testTimeout, time.Millisecond)
	for id := 1; id <= 10; id++ {
		s.fromAgent(fmt.Appendf(nil, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":%d}}`+"\n", id))
	}
	require.Eventually(t, func() bool { return len(f.sent("complete")) >= 20 }, testTimeout, time.Millisecond)
	assert.Eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.inFlight)+len(s.ending)+len(s.unanswered) == 0
	}, calls.CrossingWait+testTimeout, time.Millisecond)
}

// A recorded result that is damaged stays so. The agent hears it at once, and the shim does not
// ask again and again.
func TestADamagedResultIsFinal(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		return op == "begin" && n == 1 && apiFailure(w, http.StatusInternalServerError, "payload_damaged")
	}
	s := startShim(t, f, server.URL)
	s.call(1)
	assert.Contains(t, s.nextToolError(1), "The test says payload_damaged.")
	s.call(2)
	assert.Equal(t, doneLine(2), s.next())
	s.end()
	assert.Len(t, f.sent("begin"), 2)
}
