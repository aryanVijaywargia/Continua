package llm_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
)

// planServer answers each request with the next of bodies, and keeps the requests. Like the real
// server of a ChatGPT plan, it sends no Content-Type.
func planServer(t *testing.T, bodies ...string) (srv *httptest.Server, requests func() []string) {
	t.Helper()
	got := make(chan string, len(bodies))
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "/v1/responses", r.URL.Path)
		assert.Equal(t, "Bearer test-key", r.Header.Get("Authorization"))
		n := len(got)
		got <- string(body)
		w.Header()["Content-Type"] = nil
		_, _ = io.WriteString(w, bodies[n])
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		srv.Close()
		close(got)
		var all []string
		for body := range got {
			all = append(all, body)
		}
		return all
	}
}

// sse writes events the way the Responses API does.
func sse(events ...string) string {
	var out strings.Builder
	for _, event := range events {
		var typed struct{ Type string }
		_ = json.Unmarshal([]byte(event), &typed)
		fmt.Fprintf(&out, "event: %s\ndata: %s\n\n", typed.Type, event)
	}
	return out.String()
}

const (
	planReasoning = `{"id":"rs_1","type":"reasoning","summary":[],"encrypted_content":"sealed-1"}`
	planCompleted = `{"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":120,"input_tokens_details":{"cached_tokens":100,"cache_write_tokens":8},"output_tokens":30}}}`
)

func itemDone(item string) string {
	return `{"type":"response.output_item.done","output_index":0,"item":` + item + `}`
}

func textDelta(text string) string {
	return fmt.Sprintf(`{"type":"response.output_text.delta","delta":%q}`, text)
}

func planMessage(phase, text string) string {
	return fmt.Sprintf(`{"id":"msg","type":"message","role":"assistant","phase":%q,"content":[{"type":"output_text","text":%q}]}`, phase, text)
}

var planTools = []llm.Tool{{Name: "list_spans", Description: "Lists spans", InputSchema: json.RawMessage(`{"type":"object"}`)}}

// An answer without a Content-Type that is no event stream still fails.
func TestResponsesFailsOnAnAnswerThatIsNoStream(t *testing.T) {
	t.Parallel()
	srv, _ := planServer(t, "<html></html>\n")
	stream, err := newProvider(t, "chatgpt", srv.URL+"/v1").Stream(t.Context(), &llm.Request{Messages: []llm.Message{userText("hi")}})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, stream.Close()) })
	assert.False(t, stream.Next())
	require.Error(t, stream.Err())
}

// With store false, the next request has every item of the turn: the sealed reasoning
// unchanged, the comment with its phase, both parallel calls, and their results.
func TestResponsesRoundTrip(t *testing.T) {
	t.Parallel()
	srv, requests := planServer(t,
		sse(
			`{"type":"response.created","response":{"status":"in_progress"}}`,
			itemDone(planReasoning),
			textDelta("I "), textDelta("look."),
			itemDone(planMessage("commentary", "I look.")),
			`{"type":"response.function_call_arguments.delta","delta":"{\"id\":1}"}`,
			itemDone(`{"id":"fc_1","type":"function_call","call_id":"call_1","name":"list_spans","arguments":"{\"id\":1}"}`),
			itemDone(`{"id":"fc_2","type":"function_call","call_id":"call_2","name":"list_spans","arguments":""}`),
			planCompleted,
		),
		sse(textDelta("Done."), itemDone(planMessage("final_answer", "Done.")), planCompleted),
	)
	model := newProvider(t, "chatgpt", srv.URL+"/v1")
	ask := llm.Message{Role: llm.RoleUser, Parts: []llm.Part{llm.Text{Text: "Why?"}}}
	stream, err := model.Stream(t.Context(), &llm.Request{System: "Be short.", Messages: []llm.Message{ask}, Tools: planTools, MaxTokens: 100})
	require.NoError(t, err)
	events, err := collect(t, stream)
	require.NoError(t, err)
	deltas, calls, turn := texts(events)
	assert.Equal(t, []string{"I ", "look."}, deltas)
	assert.Equal(t, []llm.ToolCall{
		{ID: "call_1", Name: "list_spans", Input: json.RawMessage(`{"id":1}`)}, {ID: "call_2", Name: "list_spans", Input: json.RawMessage(`{}`)},
	}, calls)
	assert.Equal(t, llm.StopToolUse, turn.Stop)
	assert.Equal(t, llm.Usage{InputTokens: 120, OutputTokens: 30, CacheReadTokens: 100, CacheWriteTokens: 8}, turn.Usage)

	stream, err = model.Stream(t.Context(), &llm.Request{System: "Be short.", Tools: planTools, NoToolCalls: true, Messages: []llm.Message{
		ask, turn.Message, {Role: llm.RoleUser, Parts: []llm.Part{
			llm.ToolResult{CallID: "call_1", Content: "one"}, llm.ToolResult{CallID: "call_2", Content: "two"},
		}},
	}})
	require.NoError(t, err)
	events, err = collect(t, stream)
	require.NoError(t, err)
	_, _, turn = texts(events)
	assert.Equal(t, llm.StopEnd, turn.Stop)

	const shared = `"model":"test-model","store":false,"stream":true,"instructions":"Be short.",
		"tools":[{"type":"function","name":"list_spans","description":"Lists spans","parameters":{"type":"object"},"strict":false}]`
	sent := requests()
	require.Len(t, sent, 2)
	assert.JSONEq(t, `{`+shared+`,"input":[{"role":"user","content":"Why?"}]}`, sent[0])
	assert.JSONEq(t, `{`+shared+`,"tool_choice":"none","input":[
		{"role":"user","content":"Why?"},
		`+planReasoning+`,
		{"role":"assistant","phase":"commentary","content":"I look."},
		{"type":"function_call","call_id":"call_1","name":"list_spans","arguments":"{\"id\":1}"},
		{"type":"function_call","call_id":"call_2","name":"list_spans","arguments":"{}"},
		{"type":"function_call_output","call_id":"call_1","output":"one"},
		{"type":"function_call_output","call_id":"call_2","output":"two"}
	]}`, sent[1])
}

// Reasoning of another model, and reasoning that led to no item, stay out of the request.
func TestResponsesDropsReasoningThatTheServerRefuses(t *testing.T) {
	t.Parallel()
	srv, requests := planServer(t,
		sse(itemDone(planReasoning), `{"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"}}}`),
		sse(planCompleted),
	)
	model := newProvider(t, "chatgpt", srv.URL+"/v1")
	stream, err := model.Stream(t.Context(), &llm.Request{})
	require.NoError(t, err)
	events, err := collect(t, stream)
	require.NoError(t, err)
	_, _, turn := texts(events)
	assert.Equal(t, llm.StopMaxTokens, turn.Stop)
	require.Len(t, turn.Message.Parts, 1)

	foreign := llm.Reasoning{Source: "openai\nhttps://api.openai.com/v1\nother", Data: json.RawMessage(`"secret thoughts"`)}
	stream, err = model.Stream(t.Context(), &llm.Request{Messages: []llm.Message{
		turn.Message, {Role: llm.RoleAssistant, Parts: []llm.Part{foreign, llm.Text{Text: "Yes."}}},
	}})
	require.NoError(t, err)
	_, err = collect(t, stream)
	require.NoError(t, err)
	assert.JSONEq(t, `{"model":"test-model","store":false,"stream":true,"input":[{"role":"assistant","content":"Yes."}]}`, requests()[1])
}

func TestResponsesEnds(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		stream string
		text   string
		stop   llm.StopReason
	}{
		"two messages": {
			sse(textDelta("One."), itemDone(planMessage("commentary", "One.")), textDelta("Two."), itemDone(planMessage("final_answer", "Two.")), planCompleted),
			"One.\n\nTwo.", llm.StopEnd,
		},
		"refusal": {
			sse(`{"type":"response.refusal.delta","delta":"No."}`, itemDone(`{"type":"message","content":[{"type":"refusal","refusal":"No."}]}`), planCompleted),
			"No.", llm.StopRefusal,
		},
		"content filter": {
			sse(textDelta("Par"), `{"type":"response.incomplete","response":{"incomplete_details":{"reason":"content_filter"}}}`),
			"Par", llm.StopRefusal,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv, _ := planServer(t, tt.stream)
			stream, err := newProvider(t, "chatgpt", srv.URL+"/v1").Stream(t.Context(), &llm.Request{})
			require.NoError(t, err)
			events, err := collect(t, stream)
			require.NoError(t, err)
			deltas, _, turn := texts(events)
			assert.Equal(t, tt.text, strings.Join(deltas, ""))
			assert.Equal(t, tt.stop, turn.Stop)
			var kept []string
			for _, part := range turn.Message.Parts {
				if text, ok := part.(llm.Text); ok {
					kept = append(kept, text.Text)
				}
			}
			assert.Equal(t, tt.text, strings.Join(kept, "\n\n"))
		})
	}
}

// The API takes no output limit, so the adapter stops a runaway answer itself.
func TestResponsesStopsARunawayAnswer(t *testing.T) {
	t.Parallel()
	piece := textDelta(strings.Repeat("a", 40))
	srv, requests := planServer(t, sse(piece, piece, piece, planCompleted))
	stream, err := newProvider(t, "chatgpt", srv.URL+"/v1").Stream(t.Context(), &llm.Request{MaxTokens: 15})
	require.NoError(t, err)
	events, err := collect(t, stream)
	require.NoError(t, err)
	deltas, _, turn := texts(events)
	assert.Len(t, deltas, 2)
	assert.Equal(t, llm.StopMaxTokens, turn.Stop)
	assert.Equal(t, 20, turn.Usage.OutputTokens)
	assert.NotContains(t, requests()[0], "max_output_tokens")
}

func TestResponsesStreamErrors(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		stream string
		want   *llm.APIError // nil for a stream that broke
	}{
		"the plan is used up": {
			sse(textDelta("Par"), `{"type":"response.failed","response":{"error":{"code":"subscription_sharing_usage_limit_exceeded","message":"Usage limit reached."}}}`),
			&llm.APIError{Code: "subscription_sharing_usage_limit_exceeded", Message: "Usage limit reached."},
		},
		"error event": {
			sse(`{"type":"error","code":"server_error","message":"Try later.","param":null}`),
			&llm.APIError{Code: "server_error", Message: "Try later."},
		},
		"nested error event": {
			sse(`{"type":"error","error":{"code":"server_error","message":"Try later."}}`),
			&llm.APIError{Code: "server_error", Message: "Try later."},
		},
		"no reason":           {sse(`{"type":"response.failed","response":{}}`), &llm.APIError{Message: "the model failed"}},
		"broken":              {sse(textDelta("Par")), nil},
		"broken after a call": {sse(itemDone(`{"type":"function_call","call_id":"c","name":"n","arguments":"{}"}`)), nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv, _ := planServer(t, tt.stream)
			stream, err := newProvider(t, "chatgpt", srv.URL+"/v1").Stream(t.Context(), &llm.Request{})
			require.NoError(t, err)
			events, err := collect(t, stream)
			for _, event := range events {
				assert.NotEqual(t, llm.EventDone, event.Type)
			}
			var apiErr *llm.APIError
			if tt.want == nil {
				require.Error(t, err)
				assert.NotErrorAs(t, err, &apiErr)
				return
			}
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, tt.want, apiErr)
		})
	}
}

func TestResponsesRequestErrors(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		status int
		body   string
		want   llm.APIError
	}{
		"code": {
			http.StatusForbidden, `{"error":{"message":"Not eligible.","code":"subscription_sharing_user_not_eligible","param":"model"}}`,
			llm.APIError{StatusCode: 403, Message: "Not eligible.", Code: "subscription_sharing_user_not_eligible", Param: "model", RequestID: "req_1"},
		},
		"detail": {http.StatusUnauthorized, `{"detail":"Unauthorized"}`, llm.APIError{StatusCode: 401, Message: "Unauthorized", RequestID: "req_1"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-Request-Id", "req_1")
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			t.Cleanup(srv.Close)
			_, err := newProvider(t, "chatgpt", srv.URL).Stream(t.Context(), &llm.Request{})
			var apiErr *llm.APIError
			require.ErrorAs(t, err, &apiErr)
			assert.Equal(t, tt.want, *apiErr)
		})
	}
}

func TestPlanModels(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/models", r.URL.Path)
		assert.Equal(t, "Bearer token", r.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"models":[{"slug":"b","display_name":"Model B","visibility":"list"},{"slug":"x","visibility":"hide"},{"slug":"a","visibility":"list"}]}`)
	}))
	t.Cleanup(srv.Close)
	models, err := llm.PlanModels(t.Context(), srv.URL+"/v1", "token")
	require.NoError(t, err)
	assert.Equal(t, []llm.PlanModel{{ID: "b", Name: "Model B"}, {ID: "a", Name: "a"}}, models)
}
