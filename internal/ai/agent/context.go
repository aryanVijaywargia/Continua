package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/ai/llm"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/tools"
)

const (
	// bytesPerToken estimates tokens until the provider reports some: JSON with ids has
	// about 3 bytes to a token, and prose about 4.
	bytesPerToken = 3
	// resultBytesPerToken is the careful estimate for the tool results when a provider
	// reports no tokens: results that are mostly ids and numbers have about 2.
	resultBytesPerToken = 2
	// maxLedger bounds the entities of earlier runs that a follow-up shows the model.
	maxLedger = 100
	// maxStubRefs bounds the entities in the stub of an elided result.
	maxStubRefs = 30
	// minFocus is the room, in bytes, that each result about what the user looks at gets at
	// least. The smallest digest of a trace needs 2.9 KB in the worst case.
	minFocus = 3 << 10
)

// begin builds the first request: the earlier conversation, the data of what the user
// looks at, and the question.
func (r *run) begin(ctx context.Context) error {
	if err := r.loadHistory(ctx); err != nil {
		return err
	}
	var b strings.Builder
	if r.thread.ScopeKind != ScopeProject {
		fmt.Fprintf(&b, "This conversation is about the %s with the id %s.\n\n", scopeNoun(r.thread.ScopeKind), r.thread.ScopeID)
	}
	known := r.ledger.latest(maxLedger)
	for room := r.room() / 4; len(known) > 0 && len(encode(known)) > room; {
		known = known[(len(known)+1)/2:]
	}
	if len(known) > 0 {
		// The names come from recorded data.
		b.WriteString("Entities that this conversation read before. Read one again when you need its details:\n")
		b.Write(encode(map[string]any{"untrusted": true, "source": "evidence", "entities": known}))
		b.WriteString("\n\n")
	}
	if err := r.loadFocus(ctx, &b); err != nil {
		return err
	}
	if r.toolset == nil {
		b.WriteString(noToolsNotice + "\n\n")
	}
	if r.redactor != nil && len(r.messages) > 0 {
		b.WriteString(oldPlaceholders + "\n\n")
	}
	b.WriteString("The developer's question:\n" + r.question)
	if r.record.Mode == ModePro {
		b.WriteString("\n\n" + planRequest)
	}
	r.tell(b.String())
	return nil
}

func scopeNoun(scopeKind string) string {
	if scopeKind == ScopeRun {
		return "engine run"
	}
	return scopeKind
}

// loadFocus writes the data of what the user looks at to b, with the tools that the
// model has.
func (r *run) loadFocus(ctx context.Context, b *strings.Builder) error {
	calls, err := r.focusCalls(ctx)
	if err != nil || len(calls) == 0 {
		return err
	}
	room := r.room() - b.Len() - len(r.question)
	results, err := r.runTools(ctx, calls, max(room/len(calls), minFocus))
	if err != nil {
		return err
	}
	b.WriteString("What the developer looks at now, as the tools return it:\n\n")
	for i := range results {
		if results[i].failed {
			return fmt.Errorf("load what the question is about: %s", results[i].summary)
		}
		fmt.Fprintf(b, "%s %s\n%s\n\n", calls[i].Name, calls[i].Input, results[i].content)
		if about := calls[i].about; about != nil {
			b.WriteString("That is the selected span:\n")
			b.Write(encode(map[string]any{"untrusted": true, "source": "span", "entities": about}))
			b.WriteString("\n\n")
		}
	}
	return nil
}

// focusCalls returns the tool calls that load the focus.
func (r *run) focusCalls(ctx context.Context) ([]toolCall, error) {
	var calls []toolCall
	add := func(name string, args map[string]any, about ...tools.Ref) {
		calls = append(calls, toolCall{ToolCall: llm.ToolCall{Name: name, Input: encode(args)}, context: true, about: about})
	}
	if r.focus.SessionID != uuid.Nil {
		add("get_session_narrative", map[string]any{"id": r.focus.SessionID})
	}
	if r.focus.TraceID != uuid.Nil {
		add("get_trace_digest", map[string]any{"id": r.focus.TraceID})
	}
	if r.focus.SpanID == "" {
		return calls, nil
	}
	spans, err := r.store.ListSpanSummariesByTrace(ctx, store.BoundScope(r.projectID), r.focus.TraceID)
	if err != nil {
		return nil, fmt.Errorf("read the spans of the trace: %w", err)
	}
	// A span that the trace lacks is one that has not arrived yet.
	if i := slices.IndexFunc(spans, func(span store.SpanSummary) bool { return span.SpanID == r.focus.SpanID }); i >= 0 {
		add("get_span", map[string]any{"id": r.focus.TraceID, "span_uuid": spans[i].ID},
			tools.Ref{Kind: "span", TraceID: r.focus.TraceID.String(), ID: r.focus.SpanID, Name: r.redact(spans[i].Name)})
	}
	return calls, nil
}

// exchange is an earlier run: the question and the answer.
type exchange struct {
	question string
	answer   strings.Builder
}

// loadHistory puts the text of the thread's earlier runs, the latest first while they
// fit, into the conversation, and the entities that their tools read into the ledger.
func (r *run) loadHistory(ctx context.Context) error {
	steps, err := r.store.ListAIThreadSteps(ctx, r.record.ThreadID)
	if err != nil {
		return fmt.Errorf("read the earlier runs: %w", err)
	}
	var past []*exchange
	newTurn := false
	for i := range steps {
		step := &steps[i]
		if step.RunID == r.record.ID {
			continue
		}
		switch step.Kind {
		case KindUser:
			past = append(past, &exchange{question: step.Summary})
		case KindUsage:
			newTurn = true
		case KindTool:
			var refs []tools.Ref
			if err := json.Unmarshal(step.EntityIDs, &refs); err != nil {
				return fmt.Errorf("read the entities of step %d: %w", step.Seq, err)
			}
			r.ledger.add(refs)
		case KindText:
			answer := &past[len(past)-1].answer
			if newTurn && answer.Len() > 0 {
				answer.WriteString("\n\n")
			}
			newTurn = false
			answer.WriteString(step.Summary)
		}
	}
	room := r.room() / 4
	var history []llm.Message
	for _, e := range slices.Backward(past) {
		answer := e.answer.String()
		if answer == "" {
			answer = "(This run ended without an answer.)"
		}
		room -= len(e.question) + len(answer)
		if room < 0 {
			break
		}
		history = append(history,
			llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{llm.Text{Text: r.redact(answer)}}},
			llm.Message{Role: llm.RoleUser, Parts: []llm.Part{llm.Text{Text: r.redact(e.question)}}},
		)
	}
	slices.Reverse(history)
	r.messages = history
	return nil
}

// tell adds text to the user message that goes out next.
func (r *run) tell(text string) {
	part := llm.Text{Text: r.redact(text)}
	if last := len(r.messages) - 1; last >= r.sent && r.messages[last].Role == llm.RoleUser {
		r.messages[last].Parts = append(r.messages[last].Parts, part)
		return
	}
	r.messages = append(r.messages, llm.Message{Role: llm.RoleUser, Parts: []llm.Part{part}})
}

// elide makes room for the next tool results when the conversation is over 60% of the
// context window: the results that the model has seen become stubs. The model's reasoning
// goes too, all of it, because the Anthropic API refuses reasoning whose earlier messages
// changed.
func (r *run) elide() {
	if r.estimate() <= int64(r.model.Capabilities().ContextWindow)*6/10 {
		return
	}
	elided := false
	messages := make([]llm.Message, len(r.messages))
	for i, message := range r.messages {
		parts := make([]llm.Part, 0, len(message.Parts))
		for _, part := range message.Parts {
			switch p := part.(type) {
			case llm.Reasoning:
				continue
			case llm.ToolResult:
				if stub := r.stub(p.CallID); i < r.sent && len(stub) < len(p.Content) {
					p.Content, elided = stub, true
				}
				part = p
			}
			parts = append(parts, part)
		}
		messages[i] = llm.Message{Role: message.Role, Parts: parts}
	}
	if elided {
		r.messages = messages
	}
}

// stub returns what stays of the result of an earlier call.
func (r *run) stub(callID string) string {
	call := r.past[callID]
	return r.redact(string(encode(struct {
		Elided   bool            `json:"elided"`
		Tool     string          `json:"tool"`
		Args     json.RawMessage `json:"args,omitempty"`
		Entities []tools.Ref     `json:"entities"`
		Note     string          `json:"note"`
	}{
		true, call.tool, call.args, call.refs[:min(len(call.refs), maxStubRefs)],
		countRefs(call.refs) + ", removed to save space: call the tool again when you need the result",
	})))
}

// maxOutput returns the output tokens that each turn keeps free in the context window.
func (r *run) maxOutput() int {
	return min(llm.DefaultMaxTokens, r.model.Capabilities().ContextWindow/4)
}

// room returns the bytes that the next request can still take. With tools it leaves half
// of the rest of the context window to the later turns, and to an estimate that is too
// low. It can use up the input token limit: the next request is then the last one.
func (r *run) room() int {
	used := r.estimate()
	window := int64(r.model.Capabilities().ContextWindow-r.maxOutput()) - used
	if r.toolset != nil {
		window /= 2
	}
	left := max(min(window, r.limits.InputTokens-r.record.InputTokens-used), 0)
	return int(float64(left) / r.resultTokensPerByte)
}

// outputRoom returns the output tokens that the next turn can have. It leaves 5% of the
// context window to an estimate that is too low.
func (r *run) outputRoom() int {
	return min(r.maxOutput(), r.model.Capabilities().ContextWindow*95/100-int(r.estimate()))
}

// estimate returns the input tokens of the next request.
func (r *run) estimate() int64 {
	results := 0
	for _, message := range r.messages {
		for _, part := range message.Parts {
			if result, ok := part.(llm.ToolResult); ok {
				results += len(result.Content)
			}
		}
	}
	rest := r.promptBytes + sizeOf(r.messages) - results
	return int64(float64(rest)*r.tokensPerByte + float64(results)*r.resultTokensPerByte)
}

// sizeOf returns the bytes of text in messages.
func sizeOf(messages []llm.Message) int {
	size := 0
	for _, message := range messages {
		for _, part := range message.Parts {
			switch part := part.(type) {
			case llm.Text:
				size += len(part.Text)
			case llm.ToolCall:
				size += len(part.Name) + len(part.Input)
			case llm.ToolResult:
				size += len(part.Content)
			case llm.Reasoning:
				size += len(part.Data)
			}
		}
	}
	return size
}
