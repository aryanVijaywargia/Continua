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

// Two first requests of one client of 2026-07-28 can arrive at the same time. Both open a
// session, and both use the one that comes first. The other one ends: nothing else would end
// it, because it is in no map.
func TestFrontRequestsThatStartOneSession(t *testing.T) {
	const ping = `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"_meta":{` +
		`"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},` +
		`"io.modelcontextprotocol/clientInfo":{"name":"agent","version":"1"}}}}`
	server := newMCPServer(t, func(w http.ResponseWriter, _ *http.Request, m *message) { answerJSON(w, m, `{}`) }, nil)
	continua := newFakeContinua(t)
	var attached atomic.Int32
	var opening sync.WaitGroup
	opening.Add(2)
	front := NewFront(FrontOptions{
		API: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/attach") {
				attached.Add(1)
				defer attached.Add(-1)
			}
			continua.ServeHTTP(w, r)
		}),
		Upstream: func(string) (*Upstream, bool, error) {
			opening.Done()
			opening.Wait()
			return &Upstream{URL: server.URL}, true, nil
		},
	})
	t.Cleanup(front.Close)

	var requests sync.WaitGroup
	for range 2 {
		requests.Go(func() {
			r := httptest.NewRequest(http.MethodPost, "/mcp/toy", strings.NewReader(ping))
			r.Header.Set("MCP-Protocol-Version", "2026-07-28")
			r.Header.Set("Mcp-Method", "ping")
			w := httptest.NewRecorder()
			front.Serve(w, r, Route{Server: "toy"})
			assert.Contains(t, w.Body.String(), `"result":{}`)
		})
	}
	requests.Wait()

	require.Len(t, front.shared, 1)
	front.Close()
	assert.Eventually(t, func() bool { return attached.Load() == 0 }, 5*time.Second, 5*time.Millisecond,
		"an executor is attached after the front closed")
}
