package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/tools"
)

const (
	// maxParallel is the number of tool calls that a run makes at the same time.
	maxParallel = 4
	// minResult is the least room, in bytes, in which a tool result is of use.
	minResult = 1 << 10
	// noRoom refuses a call whose result would have less. It is short, because a turn can
	// have many such calls.
	noRoom = "not called, no room: ask for fewer calls"
)

// pastCall is a tool call of the conversation.
type pastCall struct {
	tool string
	args json.RawMessage
	refs []tools.Ref
	// invalid reports a call whose arguments were not a JSON object.
	invalid bool
}

// toolCall is a call to make.
type toolCall struct {
	llm.ToolCall
	// room bounds the result, in bytes.
	room int
	// context marks a call that loads what the user looks at. It does not count in the
	// limits of the run.
	context bool
	// about names an entity that the call reads and its result does not name.
	about []tools.Ref
}

// toolResult is the end of one tool call.
type toolResult struct {
	index int
	// content is the result as the model reads it: JSON, redacted.
	content string
	refs    []tools.Ref
	summary string
	failed  bool
	took    time.Duration
}

func callsOf(message *llm.Message) []llm.ToolCall {
	var calls []llm.ToolCall
	for _, part := range message.Parts {
		if call, ok := part.(llm.ToolCall); ok {
			calls = append(calls, call)
		}
	}
	return calls
}

// callTools makes the model's calls, as far as the limits of the run and the room for
// their results allow, and adds a result for each one to the conversation. Without room for
// one result it drops the calls, and sets r.full.
func (r *run) callTools(ctx context.Context, calls []llm.ToolCall) error {
	results := make([]llm.Part, len(calls))
	refuse := func(i int, why string) {
		results[i] = llm.ToolResult{CallID: calls[i].ID, Content: string(encode(toolError{why})), IsError: true}
	}
	request := r.messages[:r.sent]
	r.elide()
	// The refusals take room too.
	room := r.room() - len(calls)*len(noRoom)
	if r.full = room < minResult; r.full {
		// The next turn is the last one. It answers from the results of the last request, which
		// fitted, and not from their stubs.
		r.messages = append(slices.Clip(request), llm.Message{
			Role: llm.RoleAssistant, Parts: []llm.Part{llm.Text{Text: callsDropped}},
		})
		return nil
	}
	allowed := r.limits.ToolCalls - r.record.ToolCalls
	if r.timeIsUp() {
		allowed = 0
	}
	var run []toolCall
	var at []int
	for i, call := range calls {
		switch {
		case r.past[call.ID].invalid:
			refuse(i, "the arguments are not a JSON object, or they were cut: send them again")
		case int64(len(run)) >= allowed:
			refuse(i, "not called: the limit of this run is reached")
		case len(run) >= room/minResult:
			refuse(i, noRoom)
		default:
			run, at = append(run, toolCall{ToolCall: call}), append(at, i)
		}
	}
	for i := range run {
		run[i].room = room / len(run)
	}
	ended, err := r.runTools(ctx, run)
	if err != nil {
		return err
	}
	for i := range ended {
		call := run[i]
		r.past[call.ID] = pastCall{tool: call.Name, args: call.Input, refs: ended[i].refs}
		results[at[i]] = llm.ToolResult{CallID: call.ID, Content: ended[i].content, IsError: ended[i].failed}
	}
	r.messages = append(r.messages, llm.Message{Role: llm.RoleUser, Parts: results})
	return nil
}

// runTools makes the calls, at most maxParallel at a time, stores a step at the start and
// the end of each one, and returns the results in the order of the calls.
func (r *run) runTools(ctx context.Context, calls []toolCall) ([]toolResult, error) {
	results := make([]toolResult, len(calls))
	startSeq := make([]int64, len(calls))
	ended := make(chan toolResult, len(calls))
	started, active := 0, 0
	var err error
	for {
		for err == nil && started < len(calls) && active < maxParallel {
			index, call := started, &calls[started]
			if !call.context {
				r.record.ToolCalls++
			}
			err = r.save(ctx, nil, store.AIStep{
				Kind: KindToolStart, Tool: call.Name, Args: call.Input, Data: encode(details{Context: call.context}),
			})
			startSeq[index] = r.seq
			started++
			active++
			go func() {
				result := r.callTool(ctx, call)
				result.index = index
				ended <- result
			}()
		}
		if active == 0 {
			return results, err
		}
		result := <-ended
		active--
		call := &calls[result.index]
		result.refs = append(result.refs, call.about...)
		results[result.index] = result
		r.ledger.add(result.refs)
		if r.trace != nil {
			r.traceTool(startSeq[result.index], call, &result)
		}
		took := result.took.Milliseconds()
		saveErr := r.save(ctx, nil, store.AIStep{
			Kind: KindTool, Tool: call.Name, Args: call.Input,
			Result: json.RawMessage(result.content), Summary: result.summary, EntityIDs: encode(result.refs), DurationMS: &took,
			Data:      encode(details{ToolSeq: startSeq[result.index], Context: call.context, Failed: result.failed}),
			SourceIDs: sourcesOf(call.Input, result.refs),
		})
		err = errors.Join(err, saveErr, ctx.Err())
	}
}

// sourcesOf returns the ids of the traces and sessions that a call read: those of refs, and
// the ones in its arguments, because the result of get_span names no trace. An id of
// anything else does no harm: the store deletes no trace or session that has it.
func sourcesOf(args json.RawMessage, refs []tools.Ref) []uuid.UUID {
	var ids []string
	for i := range refs {
		switch refs[i].Kind {
		case "trace", "session":
			ids = append(ids, refs[i].ID)
		default:
			ids = append(ids, refs[i].TraceID)
		}
	}
	var fields map[string]any
	// A call whose arguments are not an object read nothing.
	_ = json.Unmarshal(args, &fields)
	for _, value := range fields {
		if id, ok := value.(string); ok {
			ids = append(ids, id)
		}
	}
	var sources []uuid.UUID
	for _, id := range ids {
		if source, err := uuid.Parse(id); err == nil && !slices.Contains(sources, source) {
			sources = append(sources, source)
		}
	}
	return sources
}

// toolError is the result of a call that failed.
type toolError struct {
	Error string `json:"error"`
}

// callTool makes one call, in its own goroutine. Some work does not stop with its context,
// such as a search that runs, so callTool does not wait for it after the timeout: the late
// result goes nowhere.
func (r *run) callTool(ctx context.Context, call *toolCall) toolResult {
	start := time.Now()
	options := []tools.Option{tools.CapResults(call.room), tools.OnlyTraces(r.filters)}
	if r.redactor != nil {
		options = append(options, tools.Redact(r.redactor.Redact))
	}
	dispatcher := tools.NewDispatcher(r.router, options...)
	ctx, stop := context.WithTimeout(ctx, r.toolTimeout)
	defer stop()
	answered := make(chan toolResult, 1)
	go func() { answered <- r.readTool(ctx, dispatcher, &call.ToolCall) }()
	var result toolResult
	select {
	case result = <-answered:
	case <-ctx.Done():
		result = failedCall("the run ended before the answer")
	}
	if result.failed && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		result = failedCall(fmt.Sprintf("tool %s: no answer in %s", call.Name, r.toolTimeout))
	}
	result.took = time.Since(start)
	return result
}

// readTool reads the answer of a tool. The dispatcher redacts an answer and not an error.
// Every call passes here with the context that the endpoint gets (#698).
func (r *run) readTool(ctx context.Context, dispatcher *tools.Dispatcher, call *llm.ToolCall) (result toolResult) {
	defer func() {
		if p := recover(); p != nil {
			result = failedCall(panicError(ctx, p).Error())
		}
	}()
	raw, err := dispatcher.Call(ctx, r.projectID, call.Name, call.Input)
	var refs []tools.Ref
	if err == nil {
		// Call knows the tool, so Lookup does.
		tool, _ := tools.Lookup(call.Name)
		refs, err = tool.Refs(raw)
	}
	if err != nil {
		return failedCall(r.redact(err.Error()))
	}
	summary := countRefs(refs)
	switch call.Name {
	case "get_span":
		// Its answer is the payload text of one span, without the ids of the span.
		summary = "1 span"
	case "aggregate":
		// Its groups name no record.
		if summary, err = countGroups(raw); err != nil {
			return failedCall(err.Error())
		}
	}
	return toolResult{content: string(raw), refs: refs, summary: summary}
}

func failedCall(why string) toolResult {
	return toolResult{content: string(encode(toolError{why})), summary: why, failed: true}
}

// countRefs describes refs in one line: "1 trace, 3 spans".
func countRefs(refs []tools.Ref) string {
	counts := map[string]int{}
	for i := range refs {
		counts[refs[i].Kind]++
	}
	var parts []string
	for _, kind := range []string{"session", "trace", "run", "span"} {
		switch n := counts[kind]; n {
		case 0:
		case 1:
			parts = append(parts, "1 "+kind)
		default:
			parts = append(parts, fmt.Sprintf("%d %ss", n, kind))
		}
	}
	if len(parts) == 0 {
		return "no records"
	}
	return strings.Join(parts, ", ")
}

// countGroups describes the result of aggregate in one line: "3 groups".
func countGroups(result json.RawMessage) (string, error) {
	var counted struct {
		Groups []json.RawMessage `json:"groups"`
	}
	if err := json.Unmarshal(result, &counted); err != nil {
		return "", fmt.Errorf("decode the result of aggregate: %w", err)
	}
	if len(counted.Groups) == 1 {
		return "1 group", nil
	}
	return fmt.Sprintf("%d groups", len(counted.Groups)), nil
}

func (r *run) redact(text string) string {
	if r.redactor == nil {
		return text
	}
	return r.redactor.Redact(text)
}
