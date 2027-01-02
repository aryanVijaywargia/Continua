// Package llmtest provides a scripted llm.Provider for tests of code that drives a
// model, such as the agent loop.
//
// A script is a list of turns. Each Stream call plays the next turn and records the
// request, so a test can check what the model was sent:
//
//	p := llmtest.New(
//		llmtest.Turn{ToolCalls: []llm.ToolCall{llmtest.Call("get_trace_digest", `{"trace_id":"t1"}`)}},
//		llmtest.Turn{Text: []string{"The span ", "timed out."}, Usage: llm.Usage{InputTokens: 900}},
//	)
package llmtest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
)

// Turn is one scripted model turn. With neither Err nor StreamErr, the stream sends
// each piece of Text, then each tool call, then EventDone.
type Turn struct {
	// Text is the turn's text, in the pieces the stream sends.
	Text      []string
	ToolCalls []llm.ToolCall
	Usage     llm.Usage
	// Stop is the stop reason; empty means StopToolUse for a turn with tool calls and
	// StopEnd for one without.
	Stop llm.StopReason
	// Err fails the Stream call itself, as a rejected key or an unknown model does.
	Err error
	// StreamErr ends the stream with this error after the text, in place of the tool
	// calls and EventDone, as a dropped connection does.
	StreamErr error
	// Hold, when set, keeps the stream from sending its first event until Hold is
	// closed or the context ends, which ends the stream with the context's error.
	Hold <-chan struct{}
}

// Call returns a tool call with the arguments args, a JSON object. Provider gives it an
// id when the stream sends it.
func Call(name, args string) llm.ToolCall {
	return llm.ToolCall{Name: name, Input: json.RawMessage(args)}
}

// Provider is a scripted llm.Provider. It is safe for concurrent use.
type Provider struct {
	// Caps is what Capabilities returns.
	Caps llm.Caps

	mu       sync.Mutex
	turns    []Turn
	requests []llm.Request
	calls    int
}

// New returns a provider that plays turns in order. It can call tools in parallel.
func New(turns ...Turn) *Provider {
	return &Provider{
		Caps:  llm.Caps{Tools: true, ParallelTools: true, ContextWindow: 200_000},
		turns: turns,
	}
}

// Capabilities implements llm.Provider.
func (p *Provider) Capabilities() llm.Caps { return p.Caps }

// Stream implements llm.Provider: it plays the next turn. A call past the end of the
// script fails.
func (p *Provider) Stream(ctx context.Context, req *llm.Request) (llm.Stream, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, *req)
	if len(p.requests) > len(p.turns) {
		return nil, fmt.Errorf("llmtest: the script has %d turns, and this is call %d", len(p.turns), len(p.requests))
	}
	turn := p.turns[len(p.requests)-1]
	if turn.Err != nil {
		return nil, turn.Err
	}
	return &stream{ctx: ctx, hold: turn.Hold, events: p.events(&turn), err: turn.StreamErr}, nil
}

// Requests returns the requests that Stream got, in order.
func (p *Provider) Requests() []llm.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]llm.Request(nil), p.requests...)
}

// Remaining returns the number of turns that no Stream call has played yet.
func (p *Provider) Remaining() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.turns) - len(p.requests)
}

// events lays out the turn's events. p.mu is held.
func (p *Provider) events(turn *Turn) []llm.Event {
	var events []llm.Event
	var parts []llm.Part
	for _, text := range turn.Text {
		events = append(events, llm.Event{Type: llm.EventText, Text: text})
	}
	if len(turn.Text) > 0 {
		parts = append(parts, llm.Text{Text: strings.Join(turn.Text, "")})
	}
	if turn.StreamErr != nil {
		return events
	}
	for _, call := range turn.ToolCalls {
		if call.ID == "" {
			p.calls++
			call.ID = fmt.Sprintf("call_%d", p.calls)
		}
		events = append(events, llm.Event{Type: llm.EventToolCall, ToolCall: call})
		parts = append(parts, call)
	}
	stop := turn.Stop
	switch {
	case stop != "":
	case len(turn.ToolCalls) > 0:
		stop = llm.StopToolUse
	default:
		stop = llm.StopEnd
	}
	return append(events, llm.Event{Type: llm.EventDone, Turn: llm.Turn{
		Message: llm.Message{Role: llm.RoleAssistant, Parts: parts},
		Stop:    stop,
		Usage:   turn.Usage,
	}})
}

// stream plays a laid-out turn.
type stream struct {
	ctx    context.Context
	hold   <-chan struct{}
	events []llm.Event
	cur    llm.Event
	// err ends the stream after the events.
	err    error
	failed error
}

func (s *stream) Next() bool {
	if s.failed != nil {
		return false
	}
	if s.hold != nil {
		select {
		case <-s.hold:
			s.hold = nil
		case <-s.ctx.Done():
			s.failed = s.ctx.Err()
			return false
		}
	}
	if err := s.ctx.Err(); err != nil {
		s.failed = err
		return false
	}
	if len(s.events) == 0 {
		s.failed = s.err
		return false
	}
	s.cur, s.events = s.events[0], s.events[1:]
	return true
}

func (s *stream) Event() llm.Event { return s.cur }

func (s *stream) Err() error { return s.failed }

func (s *stream) Close() error { return nil }

// ClearKeyEnv empties the environment variables that would win over a stored API key.
func ClearKeyEnv(t testing.TB) {
	t.Helper()
	t.Setenv("CONTINUA_AI_API_KEY", "")
	specs := llm.Specs()
	for i := range specs {
		if specs[i].KeyEnv != "" {
			t.Setenv(specs[i].KeyEnv, "")
		}
	}
}
