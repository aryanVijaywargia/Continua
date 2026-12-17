package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/ai/llm"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/tools"
)

// maxParallel is the number of tool calls that a run makes at the same time.
const maxParallel = 4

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

// callTools makes the model's calls, as far as the limits of the run allow, and adds a
// result for each one to the conversation.
func (r *run) callTools(ctx context.Context, calls []llm.ToolCall) error {
	results := make([]llm.Part, len(calls))
	refuse := func(i int, why string) {
		results[i] = llm.ToolResult{CallID: calls[i].ID, Content: string(encode(toolError{why})), IsError: true}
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
		default:
			run, at = append(run, toolCall{ToolCall: call}), append(at, i)
		}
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
	ended := make(chan toolResult)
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
				result := r.callTool(ctx, &call.ToolCall)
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
		took := result.took.Milliseconds()
		saveErr := r.save(ctx, nil, store.AIStep{
			Kind: KindTool, Tool: call.Name, Args: call.Input,
			Result: json.RawMessage(result.content), Summary: result.summary, EntityIDs: encode(result.refs), DurationMS: &took,
			Data: encode(details{ToolSeq: startSeq[result.index], Context: call.context, Failed: result.failed}),
		})
		err = errors.Join(err, saveErr, ctx.Err())
	}
}

// toolError is the result of a call that failed.
type toolError struct {
	Error string `json:"error"`
}

// callTool makes one call. It runs in its own goroutine.
func (r *run) callTool(ctx context.Context, call *llm.ToolCall) toolResult {
	start := time.Now()
	ctx, stop := context.WithTimeout(ctx, r.toolTimeout)
	defer stop()
	raw, err := r.tools.Call(ctx, r.projectID, call.Name, call.Input)
	var refs []tools.Ref
	if err == nil {
		// Call knows the tool, so Lookup does.
		tool, _ := tools.Lookup(call.Name)
		refs, err = tool.Refs(raw)
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("tool %s: no answer in %s", call.Name, r.toolTimeout)
		}
		why := r.redact(err.Error())
		return toolResult{content: string(encode(toolError{why})), summary: why, failed: true, took: time.Since(start)}
	}
	return toolResult{content: r.redact(string(raw)), refs: refs, summary: countRefs(refs), took: time.Since(start)}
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

func (r *run) redact(text string) string {
	if r.redactor == nil {
		return text
	}
	return r.redactor.Redact(text)
}
