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
	assert.JSONEq(t, `{"deleted": true, "content_trust": "untrusted_trace_data"}`, string(result))
	assert.Equal(t, 1, served)
}

// A router that ignores the limit returns more than the one item that the call asks
// for last. The call fails: a cut page would carry a next_cursor that skips items.
func TestCall_FailsWhenAPageDoesNotShrink(t *testing.T) {
	t.Parallel()
	var limits []string
	body, err := encode(map[string]any{
		"events": strings.Split(strings.Repeat("event,", 400), ","), "has_more": true, "next_cursor": "after-400",
	})
	require.NoError(t, err)
	router := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limits = append(limits, r.URL.Query().Get("limit"))
		_, _ = w.Write(body)
	})
	tool := &Tool{
		Name: "list_events", ReadOnly: true, Method: http.MethodGet, Path: "/api/events",
		QueryParams: []string{"after", "limit"}, Paging: pagingCursor, MaxResultBytes: 1000,
	}
	_, err = NewDispatcher(router).call(context.Background(), tool, projectID, nil)
	require.ErrorContains(t, err, "more items than the limit")
	assert.Equal(t, "1", limits[len(limits)-1])
	assert.LessOrEqual(t, len(limits), 10)
}

// A null argument counts as absent, and the API reads a negative offset as 0.
func TestCall_NullAndNegativeArguments(t *testing.T) {
	t.Parallel()
	body, err := encode(map[string]any{"traces": strings.Split(strings.Repeat("trace,", 400), ",")})
	require.NoError(t, err)
	router := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.False(t, r.URL.Query().Has("q"), "a null argument reached the API")
		_, _ = w.Write(body)
	})
	tool := &Tool{
		Name: "list_things", ReadOnly: true, Method: http.MethodGet, Path: "/api/things/{id}", PathParams: []string{"id"},
		QueryParams: []string{"limit", "offset", "q"}, Paging: pagingOffset, MaxResultBytes: 1000,
	}
	for _, args := range []string{
		`{"id": "a"}`, `{"id": "a", "offset": null, "limit": null, "q": null}`, `{"id": "a", "offset": -5}`,
	} {
		raw, err := NewDispatcher(router).call(context.Background(), tool, projectID, json.RawMessage(args))
		require.NoError(t, err, args)
		var result struct {
			Traces     []string
			NextOffset int `json:"next_offset"`
		}
		require.NoError(t, json.Unmarshal(raw, &result))
		assert.Len(t, result.Traces, result.NextOffset, args)
	}
	_, err = NewDispatcher(router).call(context.Background(), tool, projectID, json.RawMessage(`{"id": null}`))
	require.ErrorIs(t, err, ErrInvalidArguments)
}
