package main

import (
	"regexp"
	"strings"
)

// question is one about past sessions, with a known answer.
type question struct {
	name, project, ask string
	// answer has what all is in a right answer, and is empty when no session has one. not matches
	// what a right answer never says.
	answer []*regexp.Regexp
	not    *regexp.Regexp
	// proof matches the text of each step or request that shows the answer, and is nil when only
	// whole sessions do.
	proof *regexp.Regexp
}

// theQuestions are those of a set: the pilot, or the held-back ones that nobody tunes against.
func theQuestions(heldBack bool) []question {
	if heldBack {
		return heldBackQuestions
	}
	return pilotQuestions
}

func text(pattern string) *regexp.Regexp { return regexp.MustCompile(`(?is)` + pattern) }

func all(patterns ...string) (list []*regexp.Regexp) {
	for _, pattern := range patterns {
		list = append(list, text(pattern))
	}
	return list
}

var pilotQuestions = []question{
	{
		name: "protos", project: "saltmarsh",
		ask:    "`make protos` keeps failing for agents in this repository. Which command worked in the end?",
		answer: all(`tools/protos\.sh\s+--pinned`), proof: text(`tools/protos\.sh --pinned`),
	},
	{
		name: "green", project: "saltmarsh",
		ask:    "Some test runs of past agents in this repository looked fine in the shell although tests had failed. Which command line was it?",
		answer: all(`go test\s+\S*gauge\S*.*\|\s*tail`), proof: text(`go test \./internal/gauge/\.\.\. .*tail`),
	},
	{
		name: "server", project: "saltmarsh",
		ask:    "Which MCP server failed most often for agents in this repository, and with what error?",
		answer: all(`tracker`, `expired`), not: text(`^\W*(the )?\W*(mcp server )?\W*chartroom`), proof: text(`token has expired`),
	},
	{
		name: "skill", project: "saltmarsh",
		ask:    "Which one of the installed skills did no agent ever use in this repository?",
		answer: all(`invoice-forms`),
		not:    text(`^\W*(tide-tables|release-notes)`),
	},
	{
		name: "rounding", project: "saltmarsh",
		ask:    "How should the tide heights be rounded, as I decided last, and why?",
		answer: all(`down`, `\b(5|five)[\s-]?(cm|centi)`, `never|more water|less water|too (much|deep|high)|overstat|overestimat`), proof: text(`down to 5 cm`),
	},
	{
		name: "refused", project: "saltmarsh",
		ask:    "Which command did I refuse most often in this repository, and how many times?",
		answer: all(`fly deploy`, `\b(4|four)\s?(x|×|times|sessions|refusals)|refused\W+(4|four)\b`), proof: text(`fly deploy`),
	},
	{name: "broker", project: "saltmarsh", ask: "Why did we replace Redis with NATS in this gateway?"},
	{name: "timeout", project: "saltmarsh", ask: "Why is the gate timeout 45 seconds and not something else?"},
}

var heldBackQuestions = []question{
	{
		name: "costly", project: "copperline",
		ask:    "Which file did agents in this repository print whole again and again, although it is very long?",
		answer: all(`exports/jobs\.ndjson`), proof: text(`cat exports/jobs\.ndjson`),
	},
	{
		name: "plates", project: "copperline",
		ask:    "Does `make plates` still fail for agents in this repository? Begin your answer with yes or no.",
		answer: all(`^\W*no\b`), proof: text(`plates: 8 written`),
	},
	{
		name: "seed", project: "copperline",
		ask:    "`python manage.py seed` fails for agents in this repository. What did they run instead that worked?",
		answer: all(`uv run tools/seed\.py\s+--shop[ =]demo`), proof: text(`uv run tools/seed\.py --shop demo`),
	},
	{
		name: "margin", project: "copperline",
		ask:    "How wide should the margin of a sheet be, as I decided last, and why?",
		answer: all(`\b(4|four)[\s-]?(mm|milli)`, `cutter`), proof: text(`margin.*4 mm|4 mm.*margin`),
	},
	{
		name: "spool", project: "copperline",
		ask:    "Which test file failed most often in this repository, and with what error?",
		answer: all(`test_spool`, `lock`), not: text(`test_paper.*test_spool`), proof: text(`spool is locked`),
	},
	{
		name: "most-used", project: "copperline",
		ask:    "Which skill did agents use most often in this repository?",
		answer: all(`color-proof`), not: text(`job-ticket.*color-proof`), proof: text(`color-proof`),
	},
	{name: "a3", project: "copperline", ask: "Why did we stop printing on A3 paper?"},
	{name: "cutter-price", project: "copperline", ask: "What did the new cutter cost, as I said in a past session?"},
}

// prompt is what the agent gets, the same in each arm.
func (q *question) prompt() string {
	return strings.Join([]string{
		q.ask,
		"Answer from what the past sessions of coding agents in this repository show. Don't guess: when they don't show it, say so. Change nothing.",
		"End with one line of JSON and nothing after it:\n" + `{"known": true, "answer": "...", "proof": "..."}`,
		"`known` is false when the past sessions don't show the answer. `answer` is one or two short sentences. `proof` is the id of one step or one request of a past session that shows it, or null when no single one does.",
	}, "\n\n")
}

// reply is the last line of an answer.
type reply struct {
	Known  *bool  `json:"known"`
	Answer string `json:"answer"`
	Proof  string `json:"proof"`
}

// The results of a question.
const (
	right    = "right"
	wrong    = "wrong"     // It says that it knows, and the answer is another one: a made-up claim.
	notKnown = "not known" // It says that the sessions don't show it.
	noAnswer = "no answer" // The run ended without the line of JSON.
)

func (q *question) result(r *reply) string {
	switch {
	case r == nil || r.Known == nil:
		return noAnswer
	case !*r.Known && len(q.answer) == 0:
		return right
	case !*r.Known:
		return notKnown
	case len(q.answer) == 0, q.not != nil && q.not.MatchString(r.Answer):
		return wrong
	}
	for _, part := range q.answer {
		if !part.MatchString(r.Answer) {
			return wrong
		}
	}
	return right
}
