package shim

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const ignoredID = "$.id"

// ignoring makes the fake continua leave these paths out of the keys of the run: it answers a begin
// that was keyed by others with the right ones. then answers the others, or the fake does.
func ignoring(t *testing.T, f *fakeContinua, paths func(n int) []string, then func(op string, n int, w http.ResponseWriter) bool) {
	t.Helper()
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		if op == "begin" {
			begin := decodeBegin(t, f.sent("begin")[n-1].body)
			assert.NotNil(t, begin.IgnoreArgs, "each begin says its paths")
			if want := paths(n); begin.IgnoreArgs != nil && !slices.Equal(want, *begin.IgnoreArgs) {
				w.WriteHeader(http.StatusConflict)
				body, _ := json.Marshal(map[string]any{"code": "run_changed", "message": "The test says so.", "run_id": f.run, "ignore_args": want})
				_, _ = w.Write(body)
				return true
			}
		}
		return then != nil && then(op, n, w)
	}
}

func always(paths ...string) func(int) []string { return func(int) []string { return paths } }

func decodeBegin(t *testing.T, body []byte) beginRequest {
	t.Helper()
	var begin beginRequest
	assert.NoError(t, json.Unmarshal(body, &begin))
	return begin
}

// write sends a call with a request id of its own.
func (s *scene) write(id int, requestID string) {
	s.t.Helper()
	s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"write","arguments":{"n":1,"id":%q}}}`, id, requestID))
}

func (s *scene) cancel(id int) {
	s.t.Helper()
	s.send(fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":%d}}`, id))
}

// sentArgs returns the arguments of the calls that the MCP server got.
func sentArgs(t *testing.T, server *mcpServer) (args []string) {
	t.Helper()
	for _, got := range server.received(methodToolsCall) {
		args = append(args, string(got.fields()["arguments"]))
	}
	return args
}

// The first call of a session learns the ignored arguments from the answer to its begin, before it
// runs. The next one knows them.
func TestTheFirstCallLearnsTheIgnoredArguments(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	ignoring(t, f, always(ignoredID), nil)
	s := startShim(t, f, server.URL)
	s.write(1, "a")
	assert.Equal(t, doneLine(1), s.next())
	s.write(2, "b")
	assert.Equal(t, doneLine(2), s.next())
	begins := f.sent("begin")
	require.Len(t, begins, 3)
	first, again, second := decodeBegin(t, begins[0].body), decodeBegin(t, begins[1].body), decodeBegin(t, begins[2].body)
	assert.Empty(t, *first.IgnoreArgs)
	assert.Equal(t, first.ClientCallId, again.ClientCallId)
	assert.Equal(t, []int32{1, 1, 2}, []int32{first.Occurrence, again.Occurrence, second.Occurrence})
	assert.Equal(t, []string{`{"n":1,"id":"a"}`, `{"n":1,"id":"b"}`}, sentArgs(t, server), "each argument goes upstream as it came")
}

// Two calls that differ only in ignored arguments are equal, also when the second one comes before the
// shim knows the ignored arguments, or while the first one waits for the answer that says them.
func TestAnEqualCallWithAnotherRequestID(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"before the answer to the first begin", "while the first call runs"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			f, begun, release, done := newFakeContinua(t), make(chan struct{}), make(chan struct{}), make(chan struct{})
			server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) {
				if m.method == methodToolsCall {
					<-done
				}
				answerJSON(w, m, doneResult)
			}, nil)
			ignoring(t, f, func(n int) []string {
				if n == 1 {
					close(begun)
					<-release
				}
				return []string{ignoredID}
			}, nil)
			s := startShim(t, f, server.URL)
			s.write(1, "a")
			<-begun
			if when == "while the first call runs" {
				close(release)
				require.Eventually(t, func() bool { return len(sentArgs(t, server)) == 1 }, testTimeout, time.Millisecond)
			}
			s.write(2, "b")
			s.send(`{"jsonrpc":"2.0","id":9,"method":"ping"}`)
			assert.Equal(t, doneLine(9), s.next(), "the shim has the calls")
			if when != "while the first call runs" {
				close(release)
			}
			require.Eventually(t, func() bool { return len(sentArgs(t, server)) == 1 }, testTimeout, time.Millisecond)
			time.Sleep(50 * time.Millisecond)
			close(done)
			assert.Equal(t, doneLine(1), s.next())
			assert.Contains(t, s.nextToolError(2), "an equal call had no answer yet")
			assert.Len(t, sentArgs(t, server), 1)
			s.write(3, "c")
			assert.Equal(t, doneLine(3), s.next(), "a call after the answer runs")
		})
	}
}

// The agent cancels a write that runs, and makes it again with another request id. That call waits
// until continua has the end of the first one, so continua decides about it with all it has to know.
func TestARetryWithAnotherRequestIDWaitsForTheRecord(t *testing.T) {
	t.Parallel()
	f, done, recording, recorded := newFakeContinua(t), make(chan struct{}), make(chan struct{}, 10), make(chan struct{})
	server := newMCPServer(t, func(w http.ResponseWriter, r *http.Request, m *message) {
		if m.method == methodToolsCall {
			select {
			case <-done:
			case <-r.Context().Done():
			}
		}
		answerJSON(w, m, doneResult)
	}, nil)
	ignoring(t, f, always(ignoredID), func(op string, _ int, _ http.ResponseWriter) bool {
		if op == "complete" || op == "cancelled" {
			recording <- struct{}{}
			<-recorded
		}
		return false
	})
	s := startShim(t, f, server.URL)
	s.write(1, "a")
	require.Eventually(t, func() bool { return len(sentArgs(t, server)) == 1 }, testTimeout, time.Millisecond)
	s.cancel(1)
	<-recording
	s.write(2, "b")
	time.Sleep(100 * time.Millisecond)
	assert.Len(t, f.sent("begin"), 2, "the retry waits for the record")
	close(recorded)
	close(done)
	requireSent[beginRequest](t, f, "begin", 3)
	assert.Equal(t, int32(2), decodeBegin(t, f.sent("begin")[2].body).Occurrence)
	assert.NotEmpty(t, f.sent("complete"))
}

// The answer to the begin of a call is lost, and the agent makes the call again with another request
// id. The begin is the one of the first call, so what runs is what continua has for it.
func TestARetryWithAnotherRequestIDTakesTheBeginOver(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	ignoring(t, f, always(ignoredID), func(op string, n int, w http.ResponseWriter) bool {
		if op != "begin" {
			return false
		}
		if *decodeBegin(t, f.sent("begin")[n-1].body).JsonrpcId == "1" {
			return apiFailure(w, http.StatusInternalServerError, "internal_error")
		}
		_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":1,"action":"execute","effective_args":{"id":"a","n":1}}`, f.run)
		return true
	})
	s := startShim(t, f, server.URL, func(cfg *Config) { cfg.BeginWait = 300 * time.Millisecond })
	s.write(1, "a")
	assert.Contains(t, s.nextToolError(1), "This call was not sent to the MCP server")
	s.write(2, "b")
	assert.Equal(t, doneLine(2), s.next())
	begins := f.sent("begin")
	first, last := decodeBegin(t, begins[1].body), decodeBegin(t, begins[len(begins)-1].body)
	assert.Equal(t, first.ClientCallId, last.ClientCallId)
	assert.Equal(t, first.Occurrence, last.Occurrence)
	require.Len(t, sentArgs(t, server), 1)
	assert.JSONEq(t, `{"id":"a","n":1}`, sentArgs(t, server)[0], "the arguments of the step")
}

// The run of a session changes to one that ignores other arguments, and back. Each begin has the key of
// its own run, and its own count there.
func TestTheRunChangesWithOtherIgnoredArguments(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	other := uuid.New()
	runs := map[uuid.UUID][]string{f.run: {ignoredID}, other: {"$.time", `$["a.b"]`}}
	now := func(call string) uuid.UUID {
		if strings.Contains("34", call) {
			return other
		}
		return f.run
	}
	type counted struct {
		run        uuid.UUID
		occurrence int32
	}
	var got []counted
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		if op != "begin" {
			return false
		}
		begin := decodeBegin(t, f.sent("begin")[n-1].body)
		run := now(*begin.JsonrpcId)
		if !slices.Equal(*begin.IgnoreArgs, runs[run]) || begin.OccurrenceRunId != nil && *begin.OccurrenceRunId != run {
			w.WriteHeader(http.StatusConflict)
			body, _ := json.Marshal(map[string]any{"code": "run_changed", "message": "m", "run_id": run, "ignore_args": runs[run]})
			_, _ = w.Write(body)
			return true
		}
		got = append(got, counted{run, begin.Occurrence})
		_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":%d,"action":"execute"}`, run, n)
		return true
	}
	s := startShim(t, f, server.URL)
	for id := 1; id <= 6; id++ {
		s.write(id, "same") // equal by the key of each run
		assert.Equal(t, doneLine(id), s.next())
	}
	assert.Equal(t, []counted{{f.run, 1}, {f.run, 2}, {other, 1}, {other, 2}, {f.run, 3}, {f.run, 4}}, got)
}

// A continua from before #753 does not know the field and keys each call by all its arguments, so the
// shim does too.
func TestIgnoredArgumentsOfAnOlderServer(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	s := startShim(t, f, server.URL)
	for i, requestID := range []string{"a", "b", "a"} {
		s.write(i, requestID)
		assert.Equal(t, doneLine(i), s.next())
	}
	var occurrences []int32
	for _, sent := range f.sent("begin") {
		occurrences = append(occurrences, decodeBegin(t, sent.body).Occurrence)
	}
	assert.Equal(t, []int32{1, 1, 2}, occurrences)
	assert.Len(t, sentArgs(t, server), 3)
}

// A newer continua can ignore an argument that this shim cannot read. The call does not run.
func TestAnIgnoredArgumentThatTheShimCannotRead(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	ignoring(t, f, always("$..id"), nil)
	s := startShim(t, f, server.URL)
	s.write(1, "a")
	assert.Contains(t, s.nextToolError(1), "This call did not run")
	assert.Empty(t, sentArgs(t, server))
}
