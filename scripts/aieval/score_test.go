package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// demoFromFiles builds the demo data from the sample batches of continua demo, with the
// trace name in place of each id that the server gives out.
func demoFromFiles(t *testing.T) *demo {
	t.Helper()
	paths, err := filepath.Glob("../../cmd/continua/demodata/*.json")
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	d := &demo{projectID: "p", traces: map[string]string{}, spans: map[string][]string{}, sessions: map[string]string{}}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var batch struct {
			Traces []struct {
				TraceID   string `json:"trace_id"`
				SessionID string `json:"session_id"`
				Name      string
			}
			Spans []struct {
				TraceID string `json:"trace_id"`
				SpanID  string `json:"span_id"`
			}
		}
		require.NoError(t, json.Unmarshal(data, &batch))
		names := map[string]string{}
		for _, trace := range batch.Traces {
			names[trace.TraceID] = trace.Name
			d.traces[trace.Name] = "id-" + trace.Name
			d.sessions[trace.SessionID] = "id-" + trace.SessionID
		}
		for _, span := range batch.Spans {
			id := "id-" + names[span.TraceID]
			d.spans[id] = append(d.spans[id], span.SpanID)
		}
	}
	return d
}

// The questions are about 30, each with a scope and evidence that the demo data holds.
func TestQuestionsFitTheDemoData(t *testing.T) {
	t.Parallel()
	questions, err := loadQuestions(questionsJSON)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(questions), 25)
	assert.LessOrEqual(t, len(questions), 40)
	d := demoFromFiles(t)
	for i := range questions {
		q := &questions[i]
		_, _, err := d.scopeOf(q.Scope)
		require.NoError(t, err, q.ID)
		for _, name := range q.Evidence {
			key, err := d.key(name)
			require.NoError(t, err, q.ID)
			assert.True(t, d.exists(key), "%s: %s", q.ID, name)
		}
		// The known answer is a correct answer.
		r, err := score(q, &answer{Text: q.Answer, Status: "done"}, d)
		require.NoError(t, err)
		assert.True(t, r.Correct, "%s: the known answer misses %v", q.ID, r.Missing)
	}
}

func TestLoadQuestionsRefuses(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"no expect":      `{"questions":[{"id":"a","question":"Why?","answer":"So."}]}`,
		"an empty group": `{"questions":[{"id":"a","question":"Why?","answer":"So.","expect":[[]]}]}`,
		"a bad pattern":  `{"questions":[{"id":"a","question":"Why?","answer":"So.","expect":[["("]]}]}`,
		"a repeated id": `{"questions":[{"id":"a","question":"Why?","answer":"So.","expect":[["so"]]},` +
			`{"id":"a","question":"How?","answer":"So.","expect":[["so"]]}]}`,
	} {
		_, err := loadQuestions([]byte(data))
		assert.Error(t, err, name)
	}
}

func TestScore(t *testing.T) {
	t.Parallel()
	d := demoFromFiles(t)
	questions, err := loadQuestions(questionsJSON)
	require.NoError(t, err)
	q := &questions[0]
	require.Equal(t, "incident-why-failed", q.ID)
	trace := d.traces["incident_triage_agent"]
	probe := "span:" + trace + "/demo-incident-probe"
	read := map[string]bool{"trace:" + trace: true, probe: true, "span:" + trace + "/never": true}

	r, err := score(q, &answer{Status: "done", read: read, Text: "The health check timed out in [[span:demo-incident-probe]] of [[trace:" + trace + "]]."}, d)
	require.NoError(t, err)
	assert.True(t, r.Correct)
	assert.Equal(t, []string{probe, "trace:" + trace}, r.Evidence, "a span without its trace gets the trace that holds it")
	assert.Empty(t, r.UnverifiedShown)
	assert.True(t, *r.CitedExpected)

	r, err = score(q, &answer{Status: "done", read: read, Text: "The dependency failed: see [[span:" + trace + "/never]], " +
		"[[trace:id-research_agent]] and [[unverified:span:" + trace + "/x]]."}, d)
	require.NoError(t, err)
	assert.False(t, r.Correct)
	assert.Equal(t, [][]string{{"timed? ?out", "timeout"}}, r.Missing)
	assert.Equal(t, []string{"span:" + trace + "/never", "trace:id-research_agent"}, r.UnverifiedShown,
		"one the demo data does not hold, and one that the run did not read")
	assert.Equal(t, 1, r.Demoted)
	assert.False(t, *r.CitedExpected)

	r, err = score(q, &answer{Status: "budget", Text: "The health check timed out."}, d)
	require.NoError(t, err)
	assert.False(t, r.Correct, "a run that did not end with an answer is not correct")
}

func TestSummarize(t *testing.T) {
	t.Parallel()
	results := func(correct, total int, unverified ...string) []result {
		out := make([]result, total)
		for i := range out {
			out[i] = result{Correct: i < correct, Evidence: []string{"trace:a"}, UnverifiedShown: []string{}, answer: answer{Status: "done"}}
		}
		out[0].UnverifiedShown = unverified
		out[0].Evidence = append(out[0].Evidence, unverified...)
		return out
	}
	unfinished := func(out []result) []result {
		out[1].Status = "limit"
		return out
	}
	for name, tc := range map[string]struct {
		report report
		pass   bool
	}{
		"80 %":                           {report{Require: "all", Results: results(24, 30)}, true},
		"under 80 %":                     {report{Require: "all", Results: results(23, 30)}, false},
		"an unverified citation":         {report{Require: "all", Results: results(30, 30, "trace:b")}, false},
		"under 80 %, citations required": {report{Require: "citations", Results: results(10, 30)}, true},
		"an unverified citation, citations required": {report{Require: "citations", Results: results(30, 30, "trace:b")}, false},
		"an unfinished run, citations required":      {report{Require: "citations", Results: unfinished(results(10, 30))}, false},
		"nothing required":                           {report{Require: "none", Results: results(0, 30, "trace:b")}, true},
		"no answer at all, nothing required":         {report{Require: "none", Results: []result{{answer: answer{Status: "error"}}}}, false},
		"a smoke run":                                {report{Smoke: true, Results: results(0, 30)}, true},
		"a smoke run, unverified":                    {report{Smoke: true, Results: results(0, 30, "trace:b")}, false},
	} {
		tc.report.summarize()
		assert.Equal(t, tc.pass, tc.report.Pass, "%s: %s", name, tc.report.Verdict)
	}
}

// The output of claude -p --output-format stream-json gives the answer, its usage and what
// the tool results named. A span counts as read when its trace's id and its span_id are in
// a result.
func TestReadStream(t *testing.T) {
	t.Parallel()
	d := demoFromFiles(t)
	trace := d.traces["incident_triage_agent"]
	result, err := json.Marshal(`{"spans":[{"trace_id":"` + trace + `","span_id":"demo-incident-probe"}]}`)
	require.NoError(t, err)
	stream := `{"type":"system","subtype":"init"}
not JSON
{"type":"assistant","message":{"content":[{"type":"text","text":"I will look."},{"type":"tool_use","name":"mcp__continua__list_spans","input":{}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","content":[{"type":"text","text":` + string(result) + `}]}]}}
{"type":"result","subtype":"success","is_error":false,"result":"It timed out.","usage":{"input_tokens":10,"cache_read_input_tokens":200,"cache_creation_input_tokens":30,"output_tokens":5}}
`
	a, err := d.readStream(strings.NewReader(stream))
	require.NoError(t, err)
	assert.Equal(t, answer{
		Text: "It timed out.", Status: "done", ToolCalls: 1, InputTokens: 240, OutputTokens: 5,
		read: map[string]bool{"trace:" + trace: true, "span:" + trace + "/demo-incident-probe": true},
	}, a)

	a, err = d.readStream(strings.NewReader(`{"type":"result","subtype":"error_max_turns","is_error":true}`))
	require.NoError(t, err)
	assert.Equal(t, "failed", a.Status)
	assert.Equal(t, "error_max_turns", a.Error)
}

// Answers that a reader marks right or wrong get the same mark from the scorer. The
// wrong ones are a wrong count, the opposite answer or a negation of the known answer;
// the right ones say it in other words. QA of #736 found most of them.
func TestScoreMarksAnswersAsAReaderDoes(t *testing.T) {
	t.Parallel()
	questions, err := loadQuestions(questionsJSON)
	require.NoError(t, err)
	byID := map[string]*question{}
	for i := range questions {
		byID[questions[i].ID] = &questions[i]
	}
	d := demoFromFiles(t)
	for _, tc := range []struct {
		id, text string
		correct  bool
	}{
		{"project-failed-count", "Two traces failed: incident_triage_agent and research_agent.", false},
		{"project-failed-count", "Only one trace failed: incident_triage_agent.", true},
		{"project-failed-count", "One: incident_triage_agent.", true},
		{"project-most-cost", "incident_triage_agent cost the most. research_agent and code_review_agent cost less.", false},
		{"project-most-cost", "research_agent has the highest cost, about $0.0011.", true},
		{"review-tests", "Yes, it has tests, and there are no failing tests.", false},
		{"review-tests", "There are no failing tests.", false},
		{"review-tests", "No. The quality scan reports has_tests: false.", true},
		{"review-tests", "The module does not have any tests.", true},
		{"research-slowest", "Yes, the run failed. synthesize_results took the longest.", false},
		{"research-slowest", "No, it completed. plan_research took the longest; synthesize_results was quick.", false},
		{"research-slowest", "No, it completed. synthesize_results took the longest, about 4.96 s.", true},
		{"incident-state", "The incident did not move to investigating: it stayed open.", false},
		{"incident-state", "It moved from open to investigating.", true},
		{"review-score", "The review did not give a score of 7; it gave 5.", false},
		{"review-score", "There is no score of 7 in this trace.", false},
		{"review-score", "The review rated the module 7/10.", true},
		{"project-trace-count", "Not three: two traces, research_agent and code_review_agent. incident_triage_agent is not in this project.", false},
		{"project-trace-count", "The project holds 3 traces: research_agent, code_review_agent and incident_triage_agent.", true},
		{"review-top-finding", "High: a `bare except` in `search()` hides index load errors.", true},
		{"review-top-finding", "A bare `except:` at line 97.", true},
		{"incident-plan-reason", "The plan says the stall most likely comes from an unresponsive dependency, so it checks health first.", true},
		{"incident-plan-reason", "It suspected a hung upstream service.", true},
		{"incident-plan-reason", "It wanted to read the logs first.", false},
		{"incident-alert", "Agent workflow stalled: no step completed in 10 min.", true},
		{"review-verdict", "The verdict was pass, with notes.", true},
		{"review-verdict", "The verdict was not a pass: fail.", false},
		{"session-research-question", `The user asked "What are the benefits of AI observability?" The synthesis reported a confidence of 0.82.`, true},
		{"incident-wait", "The probe reports duration_ms 1500.4.", true},
		{"incident-wait", "The probe span lasted 1.76 s.", true},
		{"incident-wait", "It waited 30 s.", false},
	} {
		q := byID[tc.id]
		require.NotNil(t, q, tc.id)
		r, err := score(q, &answer{Text: tc.text, Status: "done"}, d)
		require.NoError(t, err)
		assert.Equal(t, tc.correct, r.Correct, "%s: %q (missing %v, rejected %v)", tc.id, tc.text, r.Missing, r.Rejected)
	}
}
