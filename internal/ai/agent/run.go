package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/ai"
	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/ai/redact"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/tools"
)

const (
	// textInterval is how often streamed text is stored, and so sent to the clients.
	textInterval = 250 * time.Millisecond
	// saveTimeout bounds one write of a run. A write goes on when the run is cancelled.
	saveTimeout = 10 * time.Second
)

// The kinds of a step (store.AIStep). Each is one event of the stream.
const (
	KindUser      = "user"
	KindPlan      = "plan"
	KindToolStart = "tool_start"
	KindTool      = "tool"
	KindText      = "text"
	KindEvidence  = "evidence"
	KindUsage     = "usage"
	KindError     = "error"
	KindFinish    = "finish"
)

// The limits that end a run with the status budget.
const (
	reasonTurns         = "turns"
	reasonToolCalls     = "tool_calls"
	reasonInputTokens   = "input_tokens"
	reasonOutputTokens  = "output_tokens"
	reasonContextWindow = "context_window"
	reasonTime          = "time"
	reasonDailyTokens   = "daily_tokens"
	reasonPlanLimit     = "plan_limit"
)

// details is the Data of a step: the fields of its event that have no column. Its names
// are those of the AIRunEvent schema, into which internal/api decodes it.
type details struct {
	Mode     string  `json:"mode,omitempty"`
	Provider string  `json:"provider,omitempty"`
	Model    string  `json:"model,omitempty"`
	Limits   *limits `json:"limits,omitempty"`
	// Filters is nil when the user limited nothing.
	Filters *tools.TraceFilter `json:"filters,omitempty"`
	// ToolSeq is the seq of the step that started the tool call.
	ToolSeq int64 `json:"tool_seq,omitempty"`
	// Context reports a tool call that loads what the user looks at, not one of the model.
	Context bool   `json:"context,omitempty"`
	Failed  bool   `json:"failed,omitempty"`
	Usage   *usage `json:"usage,omitempty"`
	Status  string `json:"status,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// usage holds the counters of a run.
type usage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	ToolCalls    int64 `json:"tool_calls"`
	BadCitations int64 `json:"bad_citations"`
	EgressBytes  int64 `json:"egress_bytes"`
}

// run is the work on one user message. One goroutine runs execute and alone uses the
// fields, except those that other goroutines need to follow and stop it.
type run struct {
	store       store.Store
	models      Models
	model       ai.Model
	router      http.Handler
	toolTimeout time.Duration
	projectID   uuid.UUID
	thread      store.AIThread
	question    string
	focus       Focus
	filters     tools.TraceFilter
	limits      limits
	// redactor is nil when the project sends its data unredacted.
	redactor *redact.Redactor
	ledger   *ledger
	prompt   prompt
	// trace is nil when the run leaves no trace.
	trace *runTrace
	// only is the limit that leaves the run one turn, the first, or "".
	only string

	record store.AIRun
	seq    int64
	turns  int
	// messages is the conversation, of which the provider has the first sent ones.
	messages []llm.Message
	sent     int
	// tokensPerByte estimates the tokens of the next request, and resultTokensPerByte those
	// of its tool results, which count as dense before the first one. Both are the ratio of
	// the last request when the provider reported its tokens.
	tokensPerByte, resultTokensPerByte float64
	// past holds the tool calls by call id, for elision.
	past map[string]pastCall
	// full reports that the context window has no room for another tool result.
	full bool

	cancel context.CancelCauseFunc
	done   chan struct{}

	mu sync.Mutex
	// changed closes, and is replaced, at each stored step.
	changed chan struct{}
}

func (r *run) next() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.changed
}

func (r *run) notify() {
	r.mu.Lock()
	defer r.mu.Unlock()
	close(r.changed)
	r.changed = make(chan struct{})
}

// create stores the run with its first step.
func (r *run) create(ctx context.Context) error {
	r.seq = 1
	start := details{Mode: r.record.Mode, Provider: r.record.Provider, Model: r.record.Model, Limits: &r.limits}
	if r.filters != (tools.TraceFilter{}) {
		start.Filters = &r.filters
	}
	return r.store.CreateAIRun(ctx, &r.record, titleOf(r.question), &store.AIStep{
		RunID: r.record.ID, Seq: r.seq, ThreadID: r.record.ThreadID, Kind: KindUser, Summary: r.question,
		Data:      encode(start),
		CreatedAt: r.record.StartedAt,
	})
}

// save stores the counters of the run and the steps, adds tokens to today's usage, and
// wakes the clients.
func (r *run) save(ctx context.Context, tokens *store.AIUsage, steps ...store.AIStep) error {
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer stop()
	now := time.Now().UTC()
	for i := range steps {
		steps[i].Seq = r.seq + int64(i) + 1
		steps[i].RunID, steps[i].ThreadID, steps[i].CreatedAt = r.record.ID, r.record.ThreadID, now
		steps[i].Tool, steps[i].Summary = validText(steps[i].Tool), validText(steps[i].Summary)
	}
	r.record.Error = validText(r.record.Error)
	if err := r.store.SaveAIRun(ctx, &r.record, tokens, steps...); err != nil {
		return fmt.Errorf("store the run: %w", err)
	}
	r.seq += int64(len(steps))
	r.notify()
	return nil
}

// panicError logs p, which a goroutine of a run recovered, and returns the error to go on
// with. It leaves out the text of p, which can hold recorded data. Each goroutine of a run
// that does work recovers: the HTTP server does so for its own only, and any other panic
// ends the process.
func panicError(ctx context.Context, p any) error {
	slog.ErrorContext(ctx, "panic in an AI run", "panic", p, "stack", string(debug.Stack()))
	return errors.New("internal error: see the server log")
}

// execute works on the run and stores how it ended. When that fails, it tries once more
// with a fixed error text, so that no run stays running because of what its error holds.
func (r *run) execute(ctx context.Context) {
	reason, err := r.work(ctx)
	reason = r.finish(ctx, reason, err)
	if err = r.saveEnd(ctx, reason); err == nil {
		return
	}
	slog.ErrorContext(ctx, "end an AI run", "run_id", r.record.ID, "status", r.record.Status, "err", err)
	if r.record.Error != "" {
		r.record.Error = "the run failed, and its error could not be stored: see the server log"
	}
	if err := r.saveEnd(ctx, reason); err != nil {
		slog.ErrorContext(ctx, "end an AI run again", "run_id", r.record.ID, "status", r.record.Status, "err", err)
	}
}

// finish sets how the run ended, with reason or err as work returned them, and returns the
// limit that ended it, or "".
func (r *run) finish(ctx context.Context, reason string, err error) string {
	cause := context.Cause(ctx)
	switch {
	case err == nil && reason == "":
		r.record.Status = statusDone
	case err == nil:
		r.record.Status = statusBudget
	case errors.Is(cause, errCancelled):
		r.record.Status = statusCancelled
	case errors.Is(cause, ErrStopping):
		r.record.Status = statusInterrupted
	case errors.Is(cause, context.DeadlineExceeded):
		r.record.Status, reason = statusBudget, reasonTime
	case errors.Is(err, ai.ErrPlanLimit):
		r.record.Status, reason = statusBudget, reasonPlanLimit
	default:
		r.record.Status, r.record.Error = statusFailed, err.Error()
		slog.WarnContext(ctx, "AI run failed", "run_id", r.record.ID, "err", err)
	}
	finished := time.Now().UTC()
	r.record.FinishedAt = &finished
	return reason
}

// saveEnd stores the end of the run, as finish set it.
func (r *run) saveEnd(ctx context.Context, reason string) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = panicError(ctx, p)
		}
	}()
	var steps []store.AIStep
	if r.record.Error != "" {
		steps = append(steps, store.AIStep{Kind: KindError, Summary: r.record.Error})
	}
	steps = append(steps, store.AIStep{Kind: KindFinish, Data: encode(details{
		Status: r.record.Status, Reason: reason, Usage: r.usage(),
	})})
	return r.save(ctx, nil, steps...)
}

func (r *run) usage() *usage {
	return &usage{
		InputTokens: r.record.InputTokens, OutputTokens: r.record.OutputTokens, ToolCalls: r.record.ToolCalls,
		BadCitations: r.record.BadCitations, EgressBytes: r.record.EgressBytes,
	}
}

// work runs model turns and their tool calls until the model answers. It returns the
// limit that ended the run, or "". At a limit of the run the model gets one last turn
// without tools; at the daily token cap, or when the user withdraws the consent, it gets
// none.
func (r *run) work(ctx context.Context) (reason string, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = panicError(ctx, p)
		}
	}()
	if err := r.begin(ctx); err != nil {
		return "", err
	}
	if r.prompt.tools != nil {
		if reason := r.limitReached(); reason != "" {
			r.dropTools(reason)
		}
	}
	plan := r.record.Mode == ModePro && r.prompt.tools != nil
	if plan {
		r.tell(planRequest)
	}
	for {
		if err := r.models.Recheck(ctx, r.projectID, &r.model); err != nil {
			return "", err
		}
		if over, err := ai.OverDailyCap(ctx, r.store, r.model.DailyTokenCap, 1); err != nil {
			return "", err
		} else if over {
			return reasonDailyTokens, nil
		}
		if plan {
			if _, err := r.turn(ctx, KindPlan, true); err != nil {
				return "", err
			}
			r.tell(planStart)
			plan = false
			continue
		}
		// A run without tools has only the one turn.
		reason := r.only
		if r.prompt.tools != nil {
			reason = r.limitReached()
		}
		if reason != "" {
			r.tell(lastTurnRequest)
		}
		turn, err := r.turn(ctx, KindText, reason != "")
		if err != nil {
			return "", err
		}
		if calls := callsOf(&turn.Message); len(calls) > 0 {
			if err := r.callTools(ctx, calls); err != nil {
				return "", err
			}
			continue
		}
		switch {
		case turn.Stop == llm.StopMaxTokens && reason == "":
			return reasonOutputTokens, nil
		case reason == "" && !slices.ContainsFunc(turn.Message.Parts, isAnswer):
			return "", errors.New("the model returned an empty answer")
		}
		return reason, nil
	}
}

// dropTools makes the first turn the last one, at the limit reason. It takes the tools out
// of the prompt, so the data and the answer get their room.
func (r *run) dropTools(reason string) {
	r.prompt.tools, r.only = nil, reason
}

// isAnswer reports that part is text to read.
func isAnswer(part llm.Part) bool {
	text, ok := part.(llm.Text)
	return ok && strings.TrimSpace(text.Text) != ""
}

// limitReached returns the limit of the run that leaves only the last turn, or "". A
// request with tools must leave input tokens for that turn, which sends the conversation
// again with lastTurnRequest.
func (r *run) limitReached() string {
	switch {
	case r.turns >= r.limits.Turns:
		return reasonTurns
	case r.record.ToolCalls >= r.limits.ToolCalls:
		return reasonToolCalls
	case r.timeIsUp():
		return reasonTime
	case r.record.InputTokens+2*r.mostTokens()+lastTurnTokens > r.limits.InputTokens:
		return reasonInputTokens
	case r.full || r.estimate()+int64(r.maxOutput()) > int64(r.model.Capabilities().ContextWindow):
		return reasonContextWindow
	}
	return ""
}

func (r *run) timeIsUp() bool {
	return time.Since(r.record.StartedAt) >= time.Duration(r.limits.Seconds)*time.Second
}

// turn sends the conversation to the model, stores its text as steps of the kind while
// it streams, and adds its message to the conversation.
func (r *run) turn(ctx context.Context, kind string, noToolCalls bool) (_ llm.Turn, err error) {
	maxTokens := r.outputRoom()
	if maxTokens <= 0 {
		return llm.Turn{}, fmt.Errorf("the conversation does not fit in the context window of the model, %d tokens", r.model.Capabilities().ContextWindow)
	}
	r.turns++
	if r.trace != nil {
		start, input, output := time.Now(), r.record.InputTokens, r.record.OutputTokens
		defer func() { r.traceTurn(kind, start, input, output, err, context.Cause(ctx)) }()
	}
	request := &llm.Request{
		System: r.prompt.system, Messages: r.messages, Tools: r.prompt.tools, NoToolCalls: noToolCalls, MaxTokens: maxTokens,
	}
	if r.model.RemoteHost != "" {
		// The provider wrote the assistant messages itself, except the answers of earlier
		// runs, which the first request holds.
		for i := r.sent; i < len(r.messages); i++ {
			if r.sent == 0 || r.messages[i].Role == llm.RoleUser {
				r.record.EgressBytes += int64(sizeOf(r.messages[i : i+1]))
			}
		}
	}
	r.sent = len(r.messages)

	ctx, stop := context.WithCancel(ctx)
	defer stop()
	stream, err := r.model.Stream(ctx, request)
	if err != nil {
		return llm.Turn{}, fmt.Errorf("ask the model: %w", err)
	}
	defer func() { _ = stream.Close() }()
	turn, textBytes, err := r.read(ctx, stop, stream, kind)
	if usageErr := r.count(ctx, &turn.Usage, textBytes); usageErr != nil && err == nil {
		err = usageErr
	}
	if err != nil {
		return llm.Turn{}, fmt.Errorf("read the model's answer: %w", err)
	}
	if turn.Stop == llm.StopRefusal {
		return llm.Turn{}, errors.New("the model declined to answer")
	}
	parts := make([]llm.Part, 0, len(turn.Message.Parts))
	for _, part := range turn.Message.Parts {
		if call, ok := part.(llm.ToolCall); ok {
			if noToolCalls {
				// Ollama's models can call a tool anyway. The call gets no result.
				continue
			}
			if _, used := r.past[call.ID]; used {
				// Some local servers count the calls of each turn from 0.
				call.ID = fmt.Sprintf("%s_%d", call.ID, len(r.past))
			}
			var args map[string]json.RawMessage
			err := json.Unmarshal(call.Input, &args)
			invalid := err != nil || args == nil
			if invalid {
				// Such as null, or a call that the output limit cut. No API takes it back.
				call.Input = json.RawMessage(`{}`)
			}
			r.past[call.ID] = pastCall{invalid: invalid}
			call.Input = jsonEscape.ReplaceAllFunc(call.Input, replaceNULEscape)
			part = call
		}
		parts = append(parts, part)
	}
	turn.Message.Parts = parts
	if len(parts) > 0 {
		r.messages = append(r.messages, turn.Message)
	}
	return turn, nil
}

// jsonEscape matches each escape sequence of a JSON text.
var jsonEscape = regexp.MustCompile(`\\(?:u0000|.)`)

// replaceNULEscape is validText for a match of jsonEscape.
func replaceNULEscape(escape []byte) []byte {
	if string(escape) == `\u0000` {
		return []byte(`\ufffd`)
	}
	return escape
}

// read stores the text of the stream and returns the turn and the size of its text. stop
// cancels ctx, which is the context of the stream.
func (r *run) read(ctx context.Context, stop context.CancelFunc, stream llm.Stream, kind string) (turn llm.Turn, textBytes int, err error) {
	events := make(chan llm.Event)
	var panicked error
	go func() {
		defer close(events)
		defer func() {
			if p := recover(); p != nil {
				panicked = panicError(ctx, p)
			}
		}()
		for stream.Next() {
			select {
			case events <- stream.Event():
			case <-ctx.Done():
				return
			}
		}
	}()
	// Only the goroutine uses the stream until events closes.
	defer func() {
		stop()
		for range events {
		}
	}()

	pending, done := "", false
	var flush <-chan time.Time
	for {
		select {
		case <-flush:
			flush = nil
			if pending, err = r.saveText(ctx, kind, pending, false); err != nil {
				return turn, textBytes, err
			}
		case event, open := <-events:
			if !open {
				_, err := r.saveText(ctx, kind, pending, true)
				switch {
				case err != nil:
				case panicked != nil:
					err = panicked
				case stream.Err() != nil:
					err = stream.Err()
				case !done:
					err = context.Cause(ctx)
				}
				return turn, textBytes, err
			}
			switch event.Type {
			case llm.EventText:
				pending += event.Text
				textBytes += len(event.Text)
				if flush == nil && kind == KindText {
					flush = time.After(textInterval)
				}
			case llm.EventDone:
				turn, done = event.Turn, true
			}
		}
	}
}

// saveText checks the citations of text and stores it, after a step for each entity that
// it cites for the first time. It returns the end of text that may be the start of a
// citation, unless the text is final.
func (r *run) saveText(ctx context.Context, kind, text string, final bool) (string, error) {
	checked := r.ledger.check(text, final)
	if checked.text == "" {
		return checked.rest, nil
	}
	steps := make([]store.AIStep, 0, len(checked.cited)+1)
	for i := range checked.cited {
		steps = append(steps, store.AIStep{Kind: KindEvidence, EntityIDs: encode(checked.cited[i : i+1])})
	}
	r.record.BadCitations += checked.bad
	return checked.rest, r.save(ctx, nil, append(steps, store.AIStep{Kind: kind, Summary: checked.text})...)
}

// count stores the tokens of a turn, before its message joins the conversation. A provider
// that reports none, or a stream that broke, gets an estimate, so the limits and the daily
// cap still hold.
func (r *run) count(ctx context.Context, used *llm.Usage, textBytes int) error {
	input, output := int64(used.InputTokens), int64(used.OutputTokens)
	if input == 0 {
		input = r.estimate()
		output = max(output, int64(textBytes/bytesPerToken))
		r.resultTokensPerByte = 1.0 / resultBytesPerToken
	} else {
		// Some local servers leave the cached tokens out.
		r.tokensPerByte = max(float64(input)/float64(r.prompt.size()+sizeOf(r.messages)), 1.0/bytesPerToken)
		r.resultTokensPerByte = r.tokensPerByte
	}
	r.record.InputTokens += input
	r.record.OutputTokens += output
	return r.save(ctx, &store.AIUsage{
		Day: ai.Today(), Provider: r.record.Provider, Model: r.record.Model, InputTokens: input, OutputTokens: output,
	}, store.AIStep{Kind: KindUsage, Data: encode(details{Usage: r.usage()})})
}

// encode returns v, a value of this package that always encodes, as JSON.
func encode(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("agent: encode %T: %v", v, err))
	}
	return data
}
