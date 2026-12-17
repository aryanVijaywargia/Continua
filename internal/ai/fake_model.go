//go:build aifake

package ai

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/ai/llm"
	"github.com/continua-ai/continua/internal/ai/llm/llmtest"
)

// The browser tests of the AI features (web/e2e-ai) run a server with the aifake tag. Its
// every provider is this scripted model, which calls no one. A release build has no such
// tag, so it contains neither this file nor llmtest.
func init() {
	newProvider = func(cfg *llm.Config) (llm.Provider, error) {
		return fakeModel{caps: cfg.Caps}, nil
	}
}

// fakeModel picks each turn by the words of the question.
type fakeModel struct {
	caps llm.Caps
}

func (m fakeModel) Capabilities() llm.Caps { return m.caps }

func (m fakeModel) Stream(ctx context.Context, req *llm.Request) (llm.Stream, error) {
	turn := fakeTurn(req)
	turn.Usage = llm.Usage{InputTokens: 900, OutputTokens: 60}
	return llmtest.New(turn).Stream(ctx, req)
}

var (
	fakeTraceID = regexp.MustCompile(`about the trace with the id ([0-9a-f-]{36})`)
	fakeSpanID  = regexp.MustCompile(`"span_id":"([^"]+)"`)
	// The scope of a question about the project (web/src/components/ai/aiScope.ts).
	fakeNow    = regexp.MustCompile(`The time now is (\S+Z)\.`)
	fakeSince  = regexp.MustCompile(`started at or after (\S+Z)`)
	fakeStatus = regexp.MustCompile(`have the status (\w+)`)
	fakeFound  = regexp.MustCompile(`"id":"([0-9a-f-]{36})"`)
)

func fakeTurn(req *llm.Request) llmtest.Turn {
	if len(req.Tools) == 1 && req.Tools[0].Name == "ping" {
		return llmtest.Turn{ToolCalls: []llm.ToolCall{llmtest.Call("ping", `{"n":1}`), llmtest.Call("ping", `{"n":2}`)}}
	}
	last := req.Messages[len(req.Messages)-1]
	if strings.Contains(textOf(&last), "First write your plan") {
		return llmtest.Turn{Text: []string{"1. List the steps of the trace.\n2. Read the failed step."}}
	}
	// The user message with the question holds the context of the trace too.
	var asked string
	for i := range req.Messages {
		if text := textOf(&req.Messages[i]); strings.Contains(text, "The developer's question:") {
			asked = text
		}
	}
	traceID, spanID := submatch(fakeTraceID, asked), submatch(fakeSpanID, asked)
	_, question, _ := strings.Cut(asked, "The developer's question:\n")
	found, answers := last.Parts[0].(llm.ToolResult)
	switch {
	case answers || len(req.Tools) == 0:
	case traceID == "":
		return fakeSearch(question)
	default:
		return llmtest.Turn{
			Text:      []string{"I will read the steps of the trace."},
			ToolCalls: []llm.ToolCall{llmtest.Call("list_spans", fmt.Sprintf(`{"id":%q}`, traceID))},
		}
	}
	answer := []string{
		"The run failed in [[span:" + traceID + "/" + spanID + "]]: the **health check** got no answer in time.\n\n",
		"| Step | Result |\n| --- | --- |\n| `dependency_health_probe` | timed out |\n\n",
		"The whole run is [[trace:" + traceID + "]].\n\n## Hypotheses\n\n",
		"- The target was down. I did not see [[span:" + traceID + "/never-read]].",
	}
	if traceID == "" {
		answer = []string{"No trace matches."}
		if id := submatch(fakeFound, found.Content); id != "" {
			answer = []string{"The last trace that matches is [[trace:" + id + "]].\n\n", "I did not see [[trace:never-read]]."}
		}
	}
	switch {
	case strings.Contains(question, "slowly"):
		return llmtest.Turn{Text: answer, Hold: after(3 * time.Second)}
	case strings.Contains(question, "forever"):
		return llmtest.Turn{Hold: make(chan struct{})}
	case strings.Contains(question, "break"):
		return llmtest.Turn{Text: []string{"The run failed because"}, StreamErr: errors.New("the model server closed the connection")}
	case strings.Contains(question, "nested"):
		return llmtest.Turn{Text: []string{
			strings.Repeat(">", 5000) + "\n\n", strings.Repeat("- ", 1500) + "x\n\n", "The end of the nested answer.",
		}}
	case strings.Contains(question, "unsafe"):
		return llmtest.Turn{Text: []string{
			"<img src=\"https://evil.example/html.png\"> ![stolen](https://evil.example/md.png) ",
			"[click me](https://evil.example/page) <script>document.title='owned'</script>",
		}}
	}
	return llmtest.Turn{Text: answer}
}

// fakeSearch looks for the traces in the scope that the question names, and counts them.
func fakeSearch(question string) llmtest.Turn {
	var filters []string
	since := submatch(fakeSince, question)
	if since != "" {
		filters = append(filters, fmt.Sprintf(`{"field":"start_time","op":"gte","value":%q}`, since))
	}
	if status := submatch(fakeStatus, question); status != "" {
		filters = append(filters, fmt.Sprintf(`{"field":"status","op":"eq","value":%q}`, status))
	}
	if strings.Contains(question, "are engine runs") {
		filters = append(filters, `{"field":"engine_run_id","op":"exists"}`)
	}
	scope := strings.Join(filters, ",")
	return llmtest.Turn{
		Text: []string{"I will search the traces."},
		ToolCalls: []llm.ToolCall{
			llmtest.Call("search_traces", fmt.Sprintf(`{"filters":[%s]}`, scope)),
			llmtest.Call("aggregate", fmt.Sprintf(
				`{"entity":"traces","measures":["count"],"group_by":["status"],"start_time_from":%q,"start_time_to":%q,"filters":[%s]}`,
				cmp.Or(since, "2020-01-01T00:00:00Z"), submatch(fakeNow, question), scope,
			)),
		},
	}
}

func textOf(message *llm.Message) string {
	var b strings.Builder
	for _, part := range message.Parts {
		if text, ok := part.(llm.Text); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
}

func submatch(re *regexp.Regexp, text string) string {
	if m := re.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// after returns a channel that closes after d.
func after(d time.Duration) <-chan struct{} {
	done := make(chan struct{})
	time.AfterFunc(d, func() { close(done) })
	return done
}
