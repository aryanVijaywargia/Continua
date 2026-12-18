package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// The pass marks of the gate, set before the first run (#625). Do not change them after
// a run: a mark that moves with the results proves nothing.
const (
	passCorrect        = 0.80
	passUnverifiedShow = 0
)

//go:embed questions.json
var questionsJSON []byte

// question is one question of the eval with its known answer.
type question struct {
	ID string `json:"id"`
	// Scope is project, trace:<trace name> or session:<SDK session id>.
	Scope    string `json:"scope"`
	Question string `json:"question"`
	// Answer is the known answer, for the report.
	Answer string `json:"answer"`
	// Expect holds groups of patterns. An answer is correct when each group has a pattern
	// that matches it.
	Expect [][]string `json:"expect"`
	// Reject holds patterns of wrong answers, such as a wrong count or a negation, that
	// expect alone lets pass. An answer that matches one is not correct.
	Reject []string `json:"reject"`
	// Evidence names what a good answer cites: trace:<name>, span:<trace name>/<span_id>
	// or session:<SDK session id>.
	Evidence []string `json:"evidence"`

	expect [][]*regexp.Regexp
	reject []*regexp.Regexp
}

// compile compiles a pattern of the questions file: case and newlines do not matter.
func compile(id, pattern string) (*regexp.Regexp, error) {
	re, err := regexp.Compile("(?is)" + pattern)
	if err != nil {
		return nil, fmt.Errorf("question %s: %w", id, err)
	}
	return re, nil
}

func loadQuestions(data []byte) ([]question, error) {
	var file struct{ Questions []question }
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("read the questions: %w", err)
	}
	seen := map[string]bool{}
	for i := range file.Questions {
		q := &file.Questions[i]
		if q.ID == "" || seen[q.ID] || q.Question == "" || q.Answer == "" || len(q.Expect) == 0 {
			return nil, fmt.Errorf("question %d (%q) needs a new id, a question, an answer and expect", i, q.ID)
		}
		seen[q.ID] = true
		for _, group := range q.Expect {
			if len(group) == 0 {
				return nil, fmt.Errorf("question %s has an empty group in expect", q.ID)
			}
			var res []*regexp.Regexp
			for _, pattern := range group {
				re, err := compile(q.ID, pattern)
				if err != nil {
					return nil, err
				}
				res = append(res, re)
			}
			q.expect = append(q.expect, res)
		}
		for _, pattern := range q.Reject {
			re, err := compile(q.ID, pattern)
			if err != nil {
				return nil, err
			}
			q.reject = append(q.reject, re)
		}
	}
	return file.Questions, nil
}

// demo is the data of `continua demo` as the server stores it: the ids that a citation can
// name.
type demo struct {
	projectID string
	// traces maps a trace name to its id, and spans a trace id to the span_ids of its spans.
	traces map[string]string
	spans  map[string][]string
	// sessions maps the session id of the SDK to the session's id.
	sessions map[string]string
}

// key returns the citation key of a name of the questions file, such as
// span:incident_triage_agent/demo-incident-probe.
func (d *demo) key(name string) (string, error) {
	kind, ref, _ := strings.Cut(name, ":")
	switch kind {
	case "trace":
		if id := d.traces[ref]; id != "" {
			return "trace:" + id, nil
		}
	case "span":
		trace, span, _ := strings.Cut(ref, "/")
		if id := d.traces[trace]; id != "" {
			return "span:" + id + "/" + span, nil
		}
	case "session":
		if id := d.sessions[ref]; id != "" {
			return "session:" + id, nil
		}
	}
	return "", fmt.Errorf("the demo data has no %s", name)
}

// exists reports that a citation key names a record of the demo data.
func (d *demo) exists(key string) bool {
	kind, ref, _ := strings.Cut(key, ":")
	switch kind {
	case "trace":
		return len(d.spans[ref]) > 0
	case "span":
		trace, span, _ := strings.Cut(ref, "/")
		return slices.Contains(d.spans[trace], span)
	case "session":
		for _, id := range d.sessions {
			if id == ref {
				return true
			}
		}
	}
	return false
}

// normalize gives a citation of a span without its trace the trace that holds the span.
// The in-app agent does so too; a coding agent over MCP may cite a span by its span_id.
func (d *demo) normalize(key string) string {
	ref, ok := strings.CutPrefix(key, "span:")
	if !ok || strings.Contains(ref, "/") {
		return key
	}
	for trace, spans := range d.spans {
		if slices.Contains(spans, ref) {
			return "span:" + trace + "/" + ref
		}
	}
	return key
}

// answer is what a client got for one question.
type answer struct {
	Text   string `json:"text"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	// read holds the citation keys of what the run read.
	read      map[string]bool
	ToolCalls int64 `json:"tool_calls"`
	// ToolErrors counts the tool calls that failed.
	ToolErrors   int64   `json:"tool_errors"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	Seconds      float64 `json:"seconds"`
}

// result is the score of one answer.
type result struct {
	ID       string `json:"id"`
	Scope    string `json:"scope"`
	Question string `json:"question"`
	Known    string `json:"known_answer"`
	Correct  bool   `json:"correct"`
	// Missing are the groups of expect that no pattern matched, and Rejected the
	// patterns of reject that matched.
	Missing  [][]string `json:"missing,omitempty"`
	Rejected []string   `json:"rejected,omitempty"`
	// Evidence are the citations that show as evidence, and UnverifiedShown those of them
	// that the run did not read or the demo data does not hold.
	Evidence        []string `json:"evidence"`
	UnverifiedShown []string `json:"unverified_shown"`
	// Demoted counts the citations that the server marked [[unverified:...]], which show
	// as no evidence.
	Demoted int `json:"demoted"`
	// CitedExpected tells whether the answer cites one of the records of the question's
	// evidence; nil when the question names none.
	CitedExpected *bool `json:"cited_expected,omitempty"`
	answer
}

var (
	citation = regexp.MustCompile(`\[\[(trace|span|session|run):([^\[\]\s]+)\]\]`)
	demoted  = regexp.MustCompile(`\[\[unverified:`)
)

// score checks an answer against its question and the demo data.
func score(q *question, a *answer, d *demo) (result, error) {
	r := result{ID: q.ID, Scope: q.Scope, Question: q.Question, Known: q.Answer, answer: *a, Evidence: []string{}, UnverifiedShown: []string{}}
	r.Correct = a.Status == "done"
	for i, group := range q.expect {
		matched := false
		for _, re := range group {
			matched = matched || re.MatchString(a.Text)
		}
		if !matched {
			r.Correct = false
			r.Missing = append(r.Missing, q.Expect[i])
		}
	}
	for i, re := range q.reject {
		if re.MatchString(a.Text) {
			r.Correct = false
			r.Rejected = append(r.Rejected, q.Reject[i])
		}
	}
	for _, m := range citation.FindAllStringSubmatch(a.Text, -1) {
		key := d.normalize(m[1] + ":" + m[2])
		r.Evidence = append(r.Evidence, key)
		if !a.read[key] || !d.exists(key) {
			r.UnverifiedShown = append(r.UnverifiedShown, key)
		}
	}
	r.Demoted = len(demoted.FindAllString(a.Text, -1))
	if len(q.Evidence) > 0 {
		cited := false
		for _, name := range q.Evidence {
			key, err := d.key(name)
			if err != nil {
				return result{}, fmt.Errorf("question %s: %w", q.ID, err)
			}
			cited = cited || slices.Contains(r.Evidence, key) && !slices.Contains(r.UnverifiedShown, key)
		}
		r.CitedExpected = &cited
	}
	return r, nil
}
