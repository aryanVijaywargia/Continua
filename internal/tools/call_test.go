package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A Dispatcher refuses a tool that is not read-only before it reaches the router,
// unless it allows writes.
func TestCall_RefusesWritesUnlessAllowed(t *testing.T) {
	t.Parallel()
	served := 0
	router := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		served++
		_, _ = w.Write([]byte(`{"deleted": true}`))
	})
	tool := &Tool{Name: "delete_trace", Method: http.MethodDelete, Path: "/api/traces/{id}", PathParams: []string{"id"}, MaxResultBytes: 1000}
	args := json.RawMessage(`{"id": "t1"}`)

	_, err := NewDispatcher(router).call(context.Background(), tool, projectID, args)
	require.ErrorIs(t, err, ErrWriteTool)
	assert.Zero(t, served)

	result, err := NewDispatcher(router, AllowWrites()).call(context.Background(), tool, projectID, args)
	require.NoError(t, err)
	assert.JSONEq(t, `{"deleted": true}`, string(result))
	assert.Equal(t, 1, served)
}

// A cursor-paged answer that ignores the limit does not get smaller: the call stops
// asking and returns the page cut.
func TestCall_StopsWhenAPageDoesNotShrink(t *testing.T) {
	t.Parallel()
	served := 0
	body, err := encode(map[string]any{"events": strings.Split(strings.Repeat("event,", 400), ",")})
	require.NoError(t, err)
	router := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		served++
		_, _ = w.Write(body)
	})
	tool := &Tool{
		Name: "list_events", ReadOnly: true, Method: http.MethodGet, Path: "/api/events",
		QueryParams: []string{"after", "limit"}, Paging: pagingCursor, MaxResultBytes: 1000,
	}
	result, err := NewDispatcher(router).call(context.Background(), tool, projectID, nil)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(result), tool.MaxResultBytes)
	assert.Contains(t, string(result), `"truncated":true`)
	assert.LessOrEqual(t, served, maxShrinks+1)
}
