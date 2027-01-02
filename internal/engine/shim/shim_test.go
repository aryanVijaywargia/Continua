package shim

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
)

// These tests run the shim in the test process, between a fake continua that can fail at
// any point and a fake MCP server on HTTP. The tests of cmd/continua run the real ones as
// processes, with a stdio upstream.

const testTimeout = 20 * time.Second

// continuaRequest is one request that the shim sent to continua.
type continuaRequest struct {
	// op is register, attach, poll, begin, claim, complete, cancelled, abandon, withdraw, catalog
	// or recorded tools. A completion without an end is cancelled.
	op   string
	path string
	body []byte
}

// fakeContinua tells the shim to execute each call, and keeps every request.
type fakeContinua struct {
	*httptest.Server
	run uuid.UUID
	// answer answers a request in place of the fake when it returns true. n counts the
	// requests with this op from 1.
	answer func(op string, n int, w http.ResponseWriter) bool
	// detached gets a value when an attachment ends.
	detached chan struct{}

	mu       sync.Mutex
	requests []continuaRequest
	seqs     map[string]int64
}

func newFakeContinua(t *testing.T) *fakeContinua {
	t.Helper()
	f := &fakeContinua{run: uuid.New(), detached: make(chan struct{}, 100), seqs: map[string]int64{}}
	f.Server = httptest.NewServer(f)
	t.Cleanup(f.Close)
	t.Cleanup(f.CloseClientConnections)
	return f
}

func (f *fakeContinua) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	op := map[string]string{
		"/v1/executors": "register", "/v1/calls:resolve": "begin", "/v1/executors/poll": "poll",
	}[r.URL.Path]
	for suffix, name := range map[string]string{
		"/attach": "attach", ":begin": "begin", ":complete": "complete", ":abandon": "abandon", ":withdraw": "withdraw",
		":claim": "claim",
	} {
		if strings.HasSuffix(r.URL.Path, suffix) {
			op = name
		}
	}
	if strings.Contains(r.URL.Path, "/tool-catalogs/") {
		op = map[string]string{http.MethodPut: "catalog", http.MethodGet: "recorded tools"}[r.Method]
	}
	body, _ := io.ReadAll(r.Body)
	var end map[string]json.RawMessage
	if op == "complete" && json.Unmarshal(body, &end) == nil && end["result"] == nil && end["error"] == nil {
		op = "cancelled"
	}
	f.mu.Lock()
	f.requests = append(f.requests, continuaRequest{op, r.URL.Path, body})
	n := len(f.sentLocked(op))
	var begin contract.CallBeginRequest
	if op == "begin" && json.Unmarshal(body, &begin) == nil && f.seqs[begin.ClientCallId] == 0 {
		f.seqs[begin.ClientCallId] = int64(len(f.seqs) + 1)
	}
	seq := f.seqs[begin.ClientCallId]
	f.mu.Unlock()
	if f.answer != nil && f.answer(op, n, w) {
		return
	}
	switch op {
	case "attach":
		w.WriteHeader(http.StatusOK)
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
		f.detached <- struct{}{}
	case "poll":
		<-r.Context().Done()
	case "begin":
		_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":%d,"action":"execute"}`, f.run, seq)
	case "claim":
		w.WriteHeader(http.StatusNoContent) // no decision
	case "recorded tools":
		apiFailure(w, http.StatusNotFound, "not_found") // the run does not replay
	default:
		_, _ = io.WriteString(w, `{}`)
	}
}

func (f *fakeContinua) sentLocked(op string) []continuaRequest {
	var sent []continuaRequest
	for _, r := range f.requests {
		if r.op == op {
			sent = append(sent, r)
		}
	}
	return sent
}

// sent returns the requests with this op.
func (f *fakeContinua) sent(op string) []continuaRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sentLocked(op)
}

// requireSent waits for n requests with this op and decodes the last one.
func requireSent[T any](t *testing.T, f *fakeContinua, op string, n int) T {
	t.Helper()
	require.Eventually(t, func() bool { return len(f.sent(op)) >= n }, testTimeout, time.Millisecond, "%d %s requests", n, op)
	sent := f.sent(op)
	require.Len(t, sent, n, op)
	var body T
	require.NoError(t, json.Unmarshal(sent[n-1].body, &body))
	return body
}

// apiFailure answers with an error of continua.
func apiFailure(w http.ResponseWriter, status int, code string) bool {
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"code":%q,"message":"The test says %s."}`, code, code)
	return true
}

// scene is a running shim and the agent that uses it.
type scene struct {
	t        *testing.T
	continua *fakeContinua
	in       *io.PipeWriter
	lines    chan string
	ended    chan struct{}
	stderr   string
}

// startShim runs the shim with the MCP server at address.
func startShim(t *testing.T, f *fakeContinua, address string, configure ...func(*Config)) *scene {
	t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	s := &scene{
		t: t, continua: f, in: inWrite, lines: make(chan string, 100), ended: make(chan struct{}),
		stderr: filepath.Join(t.TempDir(), "stderr"),
	}
	stderr, err := os.Create(s.stderr)
	require.NoError(t, err)
	cfg := &Config{Server: "toy", URL: address, Header: http.Header{}, Continua: Continua{Endpoint: f.URL}, Stdin: inRead, Stdout: outWrite, Stderr: stderr}
	for _, c := range configure {
		c(cfg)
	}
	go func() {
		defer close(s.ended)
		defer func() { _ = stderr.Close() }()
		_, err := Run(t.Context(), t.Context(), cfg)
		assert.NoError(t, err)
	}()
	go func() {
		defer close(s.lines)
		lines := bufio.NewReader(outRead)
		for {
			line, err := lines.ReadString('\n')
			if err != nil {
				return
			}
			s.lines <- line
		}
	}()
	t.Cleanup(s.end)
	return s
}

func (s *scene) send(line string) {
	s.t.Helper()
	_, err := io.WriteString(s.in, line+"\n")
	require.NoError(s.t, err)
}

// call sends a tools/call of the tool "write".
func (s *scene) call(id int) {
	s.t.Helper()
	s.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"write","arguments":{"n":1}}}`, id))
}

// next returns the next line that the agent gets.
func (s *scene) next() string {
	s.t.Helper()
	select {
	case line, ok := <-s.lines:
		require.True(s.t, ok, "the shim closed its output")
		return strings.TrimSuffix(line, "\n")
	case <-time.After(testTimeout):
		require.FailNow(s.t, "the agent gets no message")
		return ""
	}
}

// nextToolError returns the text of the next line, a tool result that is an error.
func (s *scene) nextToolError(id int) string {
	s.t.Helper()
	var answer struct {
		ID     int        `json:"id"`
		Result toolResult `json:"result"`
	}
	line := s.next()
	require.NoError(s.t, json.Unmarshal([]byte(line), &answer), line)
	require.Equal(s.t, id, answer.ID, line)
	require.True(s.t, answer.Result.IsError, line)
	require.Len(s.t, answer.Result.Content, 1, line)
	return answer.Result.Content[0].Text
}

// end closes the input of the shim and waits for its end.
func (s *scene) end() {
	s.t.Helper()
	_ = s.in.Close()
	select {
	case <-s.ended:
	case <-time.After(testTimeout):
		require.FailNow(s.t, "the shim does not end")
	}
}

// log ends the shim and returns its standard error.
func (s *scene) log() string {
	s.t.Helper()
	s.end()
	log, err := os.ReadFile(s.stderr)
	require.NoError(s.t, err)
	return string(log)
}

// posted is a message that the MCP server got.
type posted struct {
	message
	header http.Header
}

// mcpServer is a fake MCP server on HTTP.
type mcpServer struct {
	*httptest.Server
	mu  sync.Mutex
	got []posted
}

// newMCPServer answers each POST with answer, and any other request with other, or with
// 405 without one.
func newMCPServer(
	t *testing.T, answer func(w http.ResponseWriter, r *http.Request, m *message), other http.HandlerFunc,
) *mcpServer {
	t.Helper()
	s := &mcpServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			if other == nil {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			other(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		m := parseMessage(body)
		s.mu.Lock()
		s.got = append(s.got, posted{m, r.Header})
		s.mu.Unlock()
		answer(w, r, &m)
	}))
	t.Cleanup(s.Close)
	t.Cleanup(s.CloseClientConnections)
	return s
}

// received returns the messages with this method.
func (s *mcpServer) received(method string) []posted {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(s.got), func(p posted) bool { return p.method != method })
}

// answerJSON answers a request with a result, and anything else with 202.
func answerJSON(w http.ResponseWriter, m *message, result string) {
	if !m.isRequest() {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, responseText(m, result))
}

func responseText(m *message, result string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, m.id, result)
}

const doneResult = `{"content":[{"type":"text","text":"done"}]}`

func newDoneServer(t *testing.T) *mcpServer {
	t.Helper()
	return newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) { answerJSON(w, m, doneResult) }, nil)
}

func doneLine(id int) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":%s}`, id, doneResult)
}
