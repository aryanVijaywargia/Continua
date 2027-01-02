package llmtest_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/ai/llm/llmtest"
)

func play(t *testing.T, p llm.Provider, req llm.Request) ([]llm.Event, error) {
	t.Helper()
	s, err := p.Stream(context.Background(), &req)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var events []llm.Event
	for s.Next() {
		events = append(events, s.Event())
	}
	return events, s.Err()
}

func TestProviderPlaysTheScriptInOrder(t *testing.T) {
	t.Parallel()
	usage := llm.Usage{InputTokens: 900, OutputTokens: 40}
	p := llmtest.New(
		llmtest.Turn{
			Text:      []string{"Reading."},
			ToolCalls: []llm.ToolCall{llmtest.Call("get_trace_digest", `{"trace_id":"t1"}`), llmtest.Call("list_spans", `{}`)},
		},
		llmtest.Turn{Text: []string{"It ", "timed out."}, Usage: usage},
	)
	first := llm.Request{Messages: []llm.Message{{Role: llm.RoleUser, Parts: []llm.Part{llm.Text{Text: "why?"}}}}}

	events, err := play(t, p, first)
	require.NoError(t, err)
	digest := llm.ToolCall{ID: "call_1", Name: "get_trace_digest", Input: json.RawMessage(`{"trace_id":"t1"}`)}
	spans := llm.ToolCall{ID: "call_2", Name: "list_spans", Input: json.RawMessage(`{}`)}
	assert.Equal(t, []llm.Event{
		{Type: llm.EventText, Text: "Reading."},
		{Type: llm.EventToolCall, ToolCall: digest},
		{Type: llm.EventToolCall, ToolCall: spans},
		{Type: llm.EventDone, Turn: llm.Turn{
			Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{llm.Text{Text: "Reading."}, digest, spans}},
			Stop:    llm.StopToolUse,
		}},
	}, events)

	events, err = play(t, p, llm.Request{})
	require.NoError(t, err)
	assert.Equal(t, llm.Turn{
		Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{llm.Text{Text: "It timed out."}}},
		Stop:    llm.StopEnd,
		Usage:   usage,
	}, events[len(events)-1].Turn)

	assert.Equal(t, []llm.Request{first, {}}, p.Requests())
	assert.Zero(t, p.Remaining())
	_, err = play(t, p, llm.Request{})
	require.ErrorContains(t, err, "the script has 2 turns")
}

func TestProviderPlaysFailures(t *testing.T) {
	t.Parallel()
	rejected := &llm.APIError{StatusCode: 401, Message: "invalid key"}
	dropped := errors.New("connection reset")
	p := llmtest.New(
		llmtest.Turn{Err: rejected},
		llmtest.Turn{Text: []string{"Partial"}, ToolCalls: []llm.ToolCall{llmtest.Call("list_spans", `{}`)}, StreamErr: dropped},
	)

	_, err := play(t, p, llm.Request{})
	require.ErrorIs(t, err, rejected)

	events, err := play(t, p, llm.Request{})
	require.ErrorIs(t, err, dropped)
	assert.Equal(t, []llm.Event{{Type: llm.EventText, Text: "Partial"}}, events)
}

func TestProviderHoldsATurnUntilReleasedOrCancelled(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	p := llmtest.New(llmtest.Turn{Text: []string{"late"}, Hold: release}, llmtest.Turn{Hold: make(chan struct{})})

	s, err := p.Stream(context.Background(), &llm.Request{})
	require.NoError(t, err)
	close(release)
	require.True(t, s.Next())
	assert.Equal(t, "late", s.Event().Text)

	ctx, cancel := context.WithCancel(context.Background())
	s, err = p.Stream(ctx, &llm.Request{})
	require.NoError(t, err)
	cancel()
	assert.False(t, s.Next())
	require.ErrorIs(t, s.Err(), context.Canceled)
}
