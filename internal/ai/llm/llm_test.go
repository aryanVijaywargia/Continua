package llm_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
)

// request is what a test server got.
type request struct {
	path   string
	header http.Header
	body   string
}

// replayServer answers every request with status and the body of the fixture file in
// testdata, as an event stream when status is 200. The returned channel holds the
// request.
func replayServer(t *testing.T, status int, fixture string) (*httptest.Server, <-chan request) {
	t.Helper()
	payload, err := os.ReadFile(filepath.Join("testdata", fixture))
	require.NoError(t, err)
	got := make(chan request, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		got <- request{path: r.URL.Path, header: r.Header.Clone(), body: string(body)}
		if status == http.StatusOK {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(status)
		_, _ = w.Write(payload)
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func newProvider(t *testing.T, provider, baseURL string) llm.Provider {
	t.Helper()
	p, err := llm.New(&llm.Config{Provider: provider, BaseURL: baseURL, APIKey: "test-key", Model: "test-model"})
	require.NoError(t, err)
	return p
}

// collect reads the stream to its end.
func collect(t *testing.T, s llm.Stream) ([]llm.Event, error) {
	t.Helper()
	defer func() { assert.NoError(t, s.Close()) }()
	var events []llm.Event
	for s.Next() {
		events = append(events, s.Event())
	}
	return events, s.Err()
}

// texts returns the text of the EventText events, and the turn of the EventDone event.
func texts(events []llm.Event) (deltas []string, calls []llm.ToolCall, turn llm.Turn) {
	for _, event := range events {
		switch event.Type {
		case llm.EventText:
			deltas = append(deltas, event.Text)
		case llm.EventToolCall:
			calls = append(calls, event.ToolCall)
		case llm.EventDone:
			turn = event.Turn
		}
	}
	return deltas, calls, turn
}

var digestTool = llm.Tool{
	Name:        "get_trace_digest",
	Description: "Summarize a trace.",
	InputSchema: json.RawMessage(`{"type":"object","properties":{"trace_id":{"type":"string"}}}`),
}

var spansTool = llm.Tool{
	Name:        "list_spans",
	Description: "List the spans of a trace.",
	InputSchema: json.RawMessage(`{"type":"object","properties":{"trace_id":{"type":"string"}}}`),
}

func userText(text string) llm.Message {
	return llm.Message{Role: llm.RoleUser, Parts: []llm.Part{llm.Text{Text: text}}}
}

func TestNewRejectsABadConfig(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		cfg  llm.Config
	}{
		{name: "unknown provider", cfg: llm.Config{Provider: "acme", Model: "m"}},
		{name: "no model", cfg: llm.Config{Provider: "anthropic"}},
		{name: "no base URL and no default", cfg: llm.Config{Provider: "azure", Model: "m"}},
		{name: "base URL without a scheme", cfg: llm.Config{Provider: "ollama", Model: "m", BaseURL: "localhost:11434"}},
		{name: "base URL with another scheme", cfg: llm.Config{Provider: "ollama", Model: "m", BaseURL: "ftp://host/v1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := llm.New(&tt.cfg)
			require.Error(t, err)
		})
	}
}

// An answer that is not an event stream, such as the HTML page of a wrong base URL,
// fails at once with a hint.
func TestStreamRejectsAnAnswerThatIsNotAnEventStream(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html></html>"))
	}))
	t.Cleanup(srv.Close)

	_, err := newProvider(t, "ollama", srv.URL).Stream(context.Background(), &llm.Request{Messages: []llm.Message{userText("hi")}})

	var apiErr *llm.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Contains(t, apiErr.Message, "check the base URL")
}

// A redirect is not followed, so the API key never goes to another host.
func TestStreamFollowsNoRedirect(t *testing.T) {
	t.Parallel()
	other := make(chan string, 1)
	elsewhere := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		other <- r.Header.Get("x-api-key")
	}))
	t.Cleanup(elsewhere.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)

	_, err := newProvider(t, "anthropic", srv.URL).Stream(context.Background(), &llm.Request{Messages: []llm.Message{userText("hi")}})

	var apiErr *llm.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, http.StatusTemporaryRedirect, apiErr.StatusCode)
	assert.Empty(t, other, "the other host got no request")
}

// A server can repeat the headers of a request in its error, which goes to the log, to the
// database and to the API. The key is long, so that a message that is cut ends inside it.
func TestErrorsHideTheKey(t *testing.T) {
	t.Parallel()
	key := "sk-" + strings.Repeat("secret", 100)
	ask := func(t *testing.T, provider, baseURL string) error {
		p, err := llm.New(&llm.Config{Provider: provider, BaseURL: baseURL, APIKey: key, Model: "m"})
		require.NoError(t, err)
		stream, err := p.Stream(context.Background(), &llm.Request{Messages: []llm.Message{userText("hi")}})
		if err != nil {
			return err
		}
		_, err = collect(t, stream)
		return err
	}
	embed := func(t *testing.T, provider, baseURL string) error {
		e, err := llm.NewEmbedder(&llm.Config{Provider: provider, BaseURL: baseURL, APIKey: key, Model: "m"})
		require.NoError(t, err)
		_, err = e.Embed(context.Background(), []string{"a"}, false)
		return err
	}
	for name, tt := range map[string]struct {
		provider string
		status   int
		// body gets the key in place of %s.
		body string
		ask  func(t *testing.T, provider, baseURL string) error
	}{
		"bearer token":     {"openai", 400, `{"error":{"message":"Bad header Bearer %s"}}`, ask},
		"code":             {"chatgpt", 400, `{"error":{"message":"Bad header.","code":"%s"}}`, ask},
		"x-api-key":        {"anthropic", 401, `{"error":{"message":"Bad key %s"}}`, ask},
		"api-key":          {"azure", 401, `{"error":"Bad key %s"}`, ask},
		"plain text":       {"openai", 500, "Bad header: Bearer %s", ask},
		"embedding":        {"openai", 400, `{"error":{"message":"Bad header Bearer %s"}}`, embed},
		"chat stream":      {"openai", 200, `data: {"error":{"message":"Bad key %s"}}` + "\n\n", ask},
		"no message":       {"openai", 200, `data: {"error":{"key":"%s"}}` + "\n\n", ask},
		"responses stream": {"chatgpt", 200, `data: {"type":"response.failed","response":{"error":{"message":"Bad key %s"}}}` + "\n\n", ask},
		"anthropic stream": {"anthropic", 200, `data: {"type":"error","error":{"type":"x","message":"Bad key %s"}}` + "\n\n", ask},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tt.status == http.StatusOK {
					w.Header().Set("Content-Type", "text/event-stream")
				}
				w.WriteHeader(tt.status)
				_, _ = fmt.Fprintf(w, tt.body, key)
			}))
			t.Cleanup(srv.Close)
			var apiErr *llm.APIError
			require.ErrorAs(t, tt.ask(t, tt.provider, srv.URL), &apiErr)
			assert.Contains(t, apiErr.Message+apiErr.Code, "[API key]")
			assert.NotContains(t, apiErr.Message+apiErr.Code, "secret")
		})
	}
}
