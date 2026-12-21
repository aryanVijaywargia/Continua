package shim

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// attachedAPI is the API of a front, which counts the executors that are attached.
type attachedAPI struct {
	*fakeContinua
	attached atomic.Int32
}

func (a *attachedAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/attach") {
		a.attached.Add(1)
		defer a.attached.Add(-1)
	}
	a.fakeContinua.ServeHTTP(w, r)
}

func (a *attachedAPI) requireNoneAttached(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool { return a.attached.Load() == 0 }, 5*time.Second, 5*time.Millisecond,
		"an executor is attached after the front closed")
}

// ping sends a request of a client of 2026-07-28 to the front.
func ping(front *Front) *httptest.ResponseRecorder {
	const line = `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"_meta":{` +
		`"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},` +
		`"io.modelcontextprotocol/clientInfo":{"name":"agent","version":"1"}}}}`
	r := httptest.NewRequest(http.MethodPost, "/mcp/toy", strings.NewReader(line))
	r.Header.Set("MCP-Protocol-Version", "2026-07-28")
	r.Header.Set("Mcp-Method", "ping")
	w := httptest.NewRecorder()
	front.Serve(w, r, Route{Server: "toy"})
	return w
}

// Two first requests of one client of 2026-07-28 can arrive at the same time. Both open a
// session, and both use the one that comes first. The other one ends: nothing else would end
// it, because it is in no map.
func TestFrontRequestsThatStartOneSession(t *testing.T) {
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) { answerJSON(w, m, `{}`) }, nil)
	api := &attachedAPI{fakeContinua: newFakeContinua(t)}
	var opening sync.WaitGroup
	opening.Add(2)
	front := NewFront(FrontOptions{API: api, Upstream: func(string) (*Upstream, bool, error) {
		opening.Done()
		opening.Wait()
		return &Upstream{URL: server.URL}, true, nil
	}})
	t.Cleanup(front.Close)

	var requests sync.WaitGroup
	for range 2 {
		requests.Go(func() { assert.Contains(t, ping(front).Body.String(), `"result":{}`) })
	}
	requests.Wait()
	assert.Len(t, front.shared, 1)
	front.Close()
	api.requireNoneAttached(t)
}

// Close waits for a request that starts a session, and that session ends too. A request after
// Close starts none.
func TestFrontClosesWhileASessionStarts(t *testing.T) {
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) { answerJSON(w, m, `{}`) }, nil)
	api := &attachedAPI{fakeContinua: newFakeContinua(t)}
	opening, open := make(chan struct{}), make(chan struct{})
	front := NewFront(FrontOptions{API: api, Upstream: func(string) (*Upstream, bool, error) {
		close(opening)
		<-open
		return &Upstream{URL: server.URL}, true, nil
	}})
	answer, closed := make(chan *httptest.ResponseRecorder, 1), make(chan struct{})
	go func() { answer <- ping(front) }()
	<-opening
	go func() { defer close(closed); front.Close() }()
	<-front.ctx.Done()
	select {
	case <-closed:
		t.Error("the front closed before the session that starts")
	case <-time.After(20 * time.Millisecond):
	}
	close(open)
	<-closed
	assert.Equal(t, http.StatusServiceUnavailable, (<-answer).Code)
	assert.Equal(t, http.StatusServiceUnavailable, ping(front).Code)
	api.requireNoneAttached(t)
}
