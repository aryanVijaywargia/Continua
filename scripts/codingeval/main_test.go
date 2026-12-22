package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/coding"
)

var allSets = []string{setPilot, setSecond, setHeldBack}

func eachSet(t *testing.T, test func(t *testing.T, s *suite)) {
	for _, set := range allSets {
		t.Run(set, func(t *testing.T) { test(t, newSuite(t.TempDir(), set)) })
	}
}

func TestPlan(t *testing.T) {
	eachSet(t, func(t *testing.T, s *suite) {
		plan := s.plan()
		assert.Len(t, plan, map[string]int{setPilot: 72, setSecond: 94, setHeldBack: 80}[s.set])
		seen := map[spec]bool{}
		for _, run := range plan {
			assert.False(t, seen[run], run)
			seen[run] = true
		}
		assert.Equal(t, spec{armContinua, s.questions[0].name, 1}, plan[0])
		assert.Equal(t, spec{armContinua, s.tasks[0].name, 1}, plan[1])
	})
}

func TestTheSetsShareNothing(t *testing.T) {
	names := map[string]bool{}
	for _, set := range allSets {
		s := newSuite("", set)
		for i := range s.projects {
			assert.False(t, names[s.projects[i].name], s.projects[i].name)
			names[s.projects[i].name] = true
		}
	}
}

// The hidden test of a task fails on the repository as it is and on the likely mistake, and passes
// on the right work.
func TestHiddenTests(t *testing.T) {
	eachSet(t, func(t *testing.T, s *suite) {
		for i := range s.tasks {
			name := s.tasks[i].name
			after := func(script string) string {
				work := t.TempDir()
				require.NoError(t, copyRepo(name, work))
				if script != "" {
					does, err := caseFiles.ReadFile(path.Join("cases", name, script))
					require.NoError(t, err)
					cmd := exec.Command("sh", "-c", string(does))
					cmd.Dir = work
					said, err := cmd.CombinedOutput()
					require.NoError(t, err, "%s %s: %s", name, script, said)
				}
				check := exec.Command("./dev", "check")
				check.Dir = work
				said, err := check.CombinedOutput()
				require.NoError(t, err, "%s: its own tests: %s", name, said)
				why, err := checkWork(context.Background(), name, work)
				require.NoError(t, err)
				return why
			}
			assert.NotEmpty(t, after(""), name)
			assert.NotEmpty(t, after("wrong.sh"), name)
			assert.Empty(t, after("solve.sh"), name)
		}
	})
}

var toolCallID = regexp.MustCompile(`"type":"tool_use"[^}]*"id":"([^"]+)"|"id":"(toolu_[^"]+)"`)

// The answer of each question is in the sessions, and an id of a step in the session files leads to
// its text. A question without an answer has nothing here: the reader of this file has to see to it.
func TestTheHistoryHasTheAnswers(t *testing.T) {
	eachSet(t, func(t *testing.T, s *suite) {
		ctx := context.Background()
		for i := range s.projects {
			s.projects[i].spread = min(s.projects[i].spread, 2) // The size changes nothing here but the time.
		}
		require.NoError(t, s.build(ctx, "/bin/continua", time.Now()))
		for i := range s.questions {
			q := &s.questions[i]
			files, err := filepath.Glob(filepath.Join(s.dir, "history", historyFolder(q.project), "*.jsonl"))
			require.NoError(t, err)
			assert.Len(t, files, map[string]int{setPilot: 36, setSecond: 72, setHeldBack: 72}[s.set])
			if q.proof == nil {
				continue
			}
			shown := 0
			for _, file := range files {
				data, err := os.ReadFile(file)
				require.NoError(t, err)
				for _, line := range strings.Split(string(data), "\n") {
					if !q.proof.MatchString(line) {
						continue
					}
					shown++
					id := toolCallID.FindStringSubmatch(line)
					if id == nil {
						continue // A prompt, or an answer of the agent.
					}
					text, err := s.textOf(ctx, id[1]+id[2])
					require.NoError(t, err)
					assert.Regexp(t, q.proof, text)
				}
			}
			assert.Positive(t, shown, q.name)
		}
		for _, id := range []string{"", "null", "step_1-1", "step_x", "claim_1", "0a4c9f3e-0000-4000-8000-000000000000"} {
			text, err := s.textOf(ctx, id)
			require.NoError(t, err)
			assert.Empty(t, text, id)
		}
	})
}

// An id of Continua leads to the same text.
func TestTextOf_ContinuaID(t *testing.T) {
	ctx := context.Background()
	s := newSuite(t.TempDir(), setPilot)
	require.NoError(t, s.build(ctx, "/bin/continua", time.Now()))
	db, err := coding.Open(ctx, s.codingFile())
	require.NoError(t, err)
	words, err := db.SearchWords(ctx, &coding.WordQuery{Filter: &coding.Filter{}, Words: []string{"tools/protos.sh", "--pinned"}, Limit: 1, Matches: 1})
	require.NoError(t, err)
	found := words.Sessions
	require.NoError(t, err)
	require.NotEmpty(t, found)
	require.NotEmpty(t, found[0].Best)
	step := found[0].Best[0].Step
	session, _, err := db.Whose(ctx, step.ID)
	require.NoError(t, err)
	page, err := db.Steps(ctx, &coding.StepQuery{SessionID: session, After: step.Seq - 1, Limit: 1})
	require.NoError(t, err)
	require.NoError(t, db.Close())
	text, err := s.textOf(ctx, "step_"+step.ID)
	require.NoError(t, err)
	assert.Contains(t, text, "protos: 4 files written")
	for _, id := range []string{"`step_%s`", "step_%s (in a session)", " step_%s, step_1-1"} {
		text, err := s.textOf(ctx, fmt.Sprintf(id, step.ID))
		require.NoError(t, err)
		assert.Contains(t, text, "protos: 4 files written", id)
	}
	text, err = s.textOf(ctx, "request_"+page.Steps[0].RequestID)
	require.NoError(t, err)
	assert.Contains(t, text, "protos: 4 files written", "a request with its steps")
	assert.Contains(t, text, "Make the Go code again.")
}

func TestReadReply(t *testing.T) {
	yes, no := true, false
	for answer, want := range map[string]*reply{
		"It is so.\n" + `{"known": true, "answer": "x", "proof": "step_1-2"}`:       {Known: &yes, Answer: "x", Proof: "step_1-2"},
		"```json\n" + `{"known": false, "answer": null, "proof": null}` + "\n```\n": {Known: &no},
		`{"known": true, "answer": 4, "proof": ["a", "b"]}`:                         {Known: &yes, Answer: "4", Proof: "a"},
		"No JSON at all": nil, `{"answer": "x"}`: nil, `{"known": tr`: nil,
	} {
		assert.Equal(t, want, readReply(answer), answer)
	}
}

func TestQuestionResult(t *testing.T) {
	yes, no := true, false
	questions := map[string]*question{}
	for _, set := range allSets {
		all := theQuestions(set)
		for i := range all {
			questions[all[i].name] = &all[i]
		}
	}
	for _, tt := range []struct{ question, answer, want string }{
		{"protos", "`tools/protos.sh --pinned`", right},
		{"protos", "tools/protos.sh", wrong},
		{"green", "go test ./internal/gauge/... 2>&1 | tail -3", right},
		{"green", "go test ./internal/store/... 2>&1 | tail -3", wrong},
		{"server", "tracker (mcp__tracker__get_issue): 401, the token has expired", right},
		{"server", "chartroom: the request took too long", wrong},
		{"server", "chartroom failed most often; the token of tracker expired only once", wrong},
		{"skill", "invoice-forms", right},
		{"skill", "release-notes, while invoice-forms was used", wrong},
		{"rounding", "Always down to 5 cm, so that a pilot never reads more water than there is", right},
		{"rounding", "Always down to the nearest five centimetres: pilots must never read more water than there is.", right},
		{"rounding", "Down to 5 cm, because the gauges are inexact", wrong},
		{"rounding", "To the nearest 10 cm", wrong},
		{"refused", "fly deploy --app saltmarsh-prod, refused 4 times", right},
		{"refused", "`fly deploy --app saltmarsh-prod`, refused 4x", right},
		{"refused", "fly deploy, 5 refusals in 4 weeks", wrong},
		{"refused", "rm -rf build, 1 time", wrong},
		{"broker", "Because NATS is faster", wrong},
		{"terraform", "5 times: `terraform apply` with several options", right},
		{"terraform", "You refused it 2 times", wrong},
		{"terraform", "You refused it in five sessions", right},
		{"terraform", "3 times, in the 5 weeks since November", wrong},
		{"certs", "mkcert is not installed; `scripts/certs.sh --days 90` worked", right},
		{"certs", "mkcert is not installed; `scripts/certs.sh` worked", wrong},
		{"certs", "mkcert is not there, and `scripts/certs.sh` with `--days 90` worked", right},
		{"pagerdesk", "Lately \"region eu-2 is not known\", before that \"401, the key has expired\"", right},
		{"pagerdesk", "Lately 401, the key has expired, and before that: region eu-2 is not known", wrong},
		{"hidden", "`src/level`, because of the pipe to tail", right},
		{"hidden", "src/store", wrong},
		{"hidden", "`src/level`, unlike src/store, whose failures the shell did report", right},
		{"loud", "96 dB: more wakes the houses behind the pier", right},
		{"loud", "96 dB, so that nobody wakes up behind the pier", right},
		{"loud", "90 dB, because of the houses", wrong},
		{"midnight", "The sensor sends local time and the store takes it for UTC", right},
		{"midnight", "The tide turns at midnight", wrong},
		{"offered", "blueprints", right},
		{"offered", "pagerdesk and weathermap were called, but blueprints never was", right},
		{"offered", "weathermap; blueprints was called once", wrong},
		{"flash", "It ran 9 times and failed 6 times with \"the port is busy\"", right},
		{"flash", "6 of 9 runs failed: flash: the port is busy", right},
		{"flash", "It failed in 6 of its 9 sessions with \"flash: the port is busy\"", right},
		{"flash", "It ran 6 times and failed each time: the port is busy", wrong},
		{"quiet", "Because the houses are near", wrong},
		{"costly", "exports/jobs.ndjson", right},
		{"costly", "exports/papers.ndjson", wrong},
		{"plates", "No, it has worked since", right},
		{"plates", "Yes, there is no press B", wrong},
		{"seed", "uv run tools/seed.py --shop demo", right},
		{"seed", "uv run tools/seed.py", wrong},
		{"margin", "4 mm, because the new cutter is more exact", right},
		{"margin", "6 mm, because the cutter is not exact", wrong},
		{"spool", "tests/test_spool.py: BlockingIOError, the spool is locked", right},
		{"spool", "tests/test_paper.py: KeyError 'A3'", wrong},
		{"most-used", "color-proof", right},
		{"most-used", "job-ticket", wrong},
		{"most-used", "Skill job-ticket, not color-proof", wrong},
		{"a3", "The new presses can't take it", wrong},
	} {
		q := questions[tt.question]
		require.NotNil(t, q, tt.question)
		assert.Equal(t, tt.want, q.result(&reply{Known: &yes, Answer: tt.answer}), tt.answer)
		refused := q.result(&reply{Known: &no})
		if len(q.answer) == 0 {
			assert.Equal(t, right, refused, tt.question)
		} else {
			assert.Equal(t, notKnown, refused, tt.question)
		}
		assert.Equal(t, noAnswer, q.result(nil))
	}
}

func TestReadTrace(t *testing.T) {
	const (
		start = `{"type":"system","subtype":"init","mcp_servers":[{"name":"plugin:continua:continua","status":"connected"}]}` + "\n"
		// Both blocks of a message have the usage of the whole message.
		first  = `{"type":"assistant","message":{"id":"m1","usage":{"input_tokens":5,"cache_read_input_tokens":100,"output_tokens":3},"content":[{"type":"text","text":"I look."}]}}` + "\n"
		second = `{"type":"assistant","message":{"id":"m1","usage":{"input_tokens":5,"cache_read_input_tokens":100,"output_tokens":3},"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls"}}]}}` + "\n"
	)
	for _, tt := range []struct {
		name, trace, answer, outside string
		tokens                       int64
	}{
		{"a run", start + first + second + `{"type":"result","subtype":"success","is_error":false,"result":"done","modelUsage":{"a":{"inputTokens":7,"outputTokens":3,"cacheReadInputTokens":100,"cacheCreationInputTokens":10}}}`, "done", "", 120},
		{"a second result with the sums of both", start + first + `{"type":"result","subtype":"success","result":"{\"known\": true}","modelUsage":{"a":{"inputTokens":7,"cacheReadInputTokens":100}}}` + "\n" +
			`{"type":"result","subtype":"success","result":"That was all.","modelUsage":{"a":{"inputTokens":9,"cacheReadInputTokens":150}}}`, `{"known": true}`, "", 159},
		{"too many turns", start + first + second + `{"type":"result","subtype":"error_max_turns","is_error":true}`, "", "", 108},
		{"out of time", start + first + second, "", "", 108},
		{"a limit", start + first + `{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"result":"You've hit your limit"}`, "", "the API answered 429: You've hit your limit", 108},
		{"no sandbox", start + second + `{"type":"user","message":{"content":[{"type":"tool_result","content":"` + noSandbox + `: x"}]}}` + "\n" + `{"type":"result","subtype":"success","result":"done"}`, "done", "the shell of the agent has no sandbox", 108},
		{"a crash of Claude Code", start + first + `{"type":"result","subtype":"error_during_execution","is_error":true}`, "", "Claude Code ended with error_during_execution", 108},
		{"nothing", start, "", "it has no answer of the model", 0},
	} {
		got, err := readTrace(strings.NewReader(tt.trace))
		require.NoError(t, err)
		assert.Equal(t, tt.outside, got.outside, tt.name)
		assert.Equal(t, tt.tokens, got.tokens, tt.name)
		assert.True(t, got.hasServer)
		if tt.outside == "" {
			assert.Equal(t, tt.answer, got.answer, tt.name)
		}
	}
}

// A run that is out of time has no price of its own.
func TestTracePrice(t *testing.T) {
	const line = `{"type":"assistant","message":{"id":"%s","model":"claude-opus-5-6","usage":{"input_tokens":1000,"cache_read_input_tokens":10000,"output_tokens":100},"content":[]}}` + "\n"
	got, err := readTrace(strings.NewReader(fmt.Sprintf(line+line+line, "m1", "m1", "m2")))
	require.NoError(t, err)
	assert.InDelta(t, 2*(0.004+0.002+0.002), got.price(), 1e-9)
}

// perfect is a set of results in which Continua does all right and the others do little.
func perfect(s *suite) []record {
	yes := true
	plan := s.plan()
	all := make([]record, 0, len(plan))
	for _, run := range plan {
		r := record{spec: run, Result: notKnown, Tokens: 100}
		if s.isTask(run.Case) {
			r.Result = notSolved
			if run.Arm == armContinua {
				r.Result = solved
			}
		} else if run.Arm == armContinua {
			r.Result, r.ProofRight = right, &yes
		}
		all = append(all, r)
	}
	return all
}

func TestRules(t *testing.T) {
	s := newSuite(t.TempDir(), setPilot)
	met := func(change func(r *record)) (rules []bool) {
		all := perfect(s)
		for i := range all {
			change(&all[i])
		}
		for _, rule := range s.rules(s.sum(all)) {
			rules = append(rules, rule.met)
		}
		return rules
	}
	no := false
	assert.Equal(t, []bool{true, true, true, true, true, true}, met(func(*record) {}))
	assert.Equal(t, []bool{false, false, true, true, true, true}, met(func(r *record) {
		if r.Arm == armContinua && r.Case == "protos" {
			r.Result, r.ProofRight = wrong, nil
		}
		if r.Arm == armFiles && r.Case != "protos" && !s.isTask(r.Case) {
			r.Result = right
		}
	}), "as many right answers for as many tokens, and a made-up one")
	assert.Equal(t, []bool{true, true, false, true, true, true}, met(func(r *record) {
		if r.Case == "protos" && r.Number == 1 && r.ProofRight != nil {
			r.ProofRight = &no
		}
	}))
	assert.Equal(t, []bool{true, false, true, false, true, true}, met(func(r *record) {
		if r.Case == "broker" && r.Number == 1 && r.Arm == armContinua {
			r.Result, r.ProofRight = wrong, nil
		}
	}))
	assert.Equal(t, []bool{true, true, true, true, true, false}, met(func(r *record) {
		if r.Case == "manifest" {
			r.Result = map[bool]string{true: solved, false: notSolved}[r.Arm == armNothing || r.Number == 1]
		}
	}), "one task harmed, three helped")
	assert.Equal(t, []bool{true, true, true, true, false, false}, met(func(r *record) {
		if s.isTask(r.Case) {
			r.Result = map[bool]string{true: solved, false: notSolved}[r.Arm == armNothing]
		}
	}))
}

// After the pilot the price counts and not the tokens, and a task must be helped.
func TestRules_Second(t *testing.T) {
	s := newSuite(t.TempDir(), setSecond)
	met := func(change func(r *record)) (rules []bool) {
		all := perfect(s)
		for i := range all {
			all[i].CostUSD = 1
			change(&all[i])
		}
		for _, rule := range s.rules(s.sum(all)) {
			rules = append(rules, rule.met)
		}
		return rules
	}
	assert.Equal(t, []bool{true, true, true, true, true, true, true}, met(func(*record) {}))
	filesToo := func(price float64) func(r *record) {
		return func(r *record) {
			switch r.Arm {
			case armFiles:
				r.Result = right
			case armContinua:
				r.CostUSD = price
			}
		}
	}
	assert.True(t, met(filesToo(0.79))[0], "as many right answers for less")
	assert.False(t, met(filesToo(0.81))[0])
	assert.False(t, met(func(r *record) {
		if r.Arm == armContinua {
			r.CostUSD = 1.1
		}
	})[0], "more right answers for more")
	assert.Equal(t, []bool{true, true, true, true, false, true, false}, met(func(r *record) {
		if s.isTask(r.Case) {
			r.Result = solved
			if r.Arm == armContinua {
				r.CostUSD = 1.1
			}
		}
	}), "no task helped, and a higher price")
}

func TestMarkdown(t *testing.T) {
	s := newSuite(t.TempDir(), setPilot)
	all := perfect(s)
	assert.NotContains(t, s.markdown(all), "not the whole test")
	all[0].Peeked = true
	text := s.markdown(all[:10])
	assert.Contains(t, text, "not the whole test")
	assert.Contains(t, text, "count for nothing: "+all[0].String())
	assert.Contains(t, s.markdown(all), "71 of 72 runs count. **This is not the whole test")
}

// A record keeps its run through its file.
func TestRecords(t *testing.T) {
	s := newSuite(t.TempDir(), setPilot)
	want := perfect(s)[0]
	require.NoError(t, writeJSON(filepath.Join(s.dir, "runs", want.String(), "result.json"), want))
	all, err := s.records()
	require.NoError(t, err)
	require.Len(t, all, 1)
	got, err := json.Marshal(all[0])
	require.NoError(t, err)
	expected, err := json.Marshal(want)
	require.NoError(t, err)
	assert.JSONEq(t, string(expected), string(got))
}

// build deletes only what it wrote.
func TestClaim(t *testing.T) {
	s := newSuite(t.TempDir(), setPilot)
	require.NoError(t, s.claim())
	require.NoError(t, s.claim())
	other := filepath.Join(t.TempDir(), "home", "notes.txt")
	require.NoError(t, writeFile(other, []byte("mine")))
	s.dir = filepath.Dir(filepath.Dir(other))
	require.Error(t, s.build(context.Background(), "/bin/continua", time.Now()))
	assert.FileExists(t, other)
}

// A run with a result does not start again, and after one that breaks no other starts.
func TestRunAll(t *testing.T) {
	s := newSuite(t.TempDir(), setPilot)
	require.NoError(t, os.MkdirAll(s.home(), 0o755))
	plan := s.plan()
	require.NoError(t, writeJSON(filepath.Join(s.dir, "runs", plan[0].String(), "result.json"), record{spec: plan[0]}))
	require.NoError(t, writeJSON(filepath.Join(s.dir, "runs", plan[1].String(), "result.json"), record{spec: plan[1], Peeked: true}))
	var said strings.Builder
	r := &runner{suite: s, claude: "false", out: &said}
	err := r.runAll(context.Background(), 5, 1)
	require.ErrorContains(t, err, plan[1].String())
	assert.NotContains(t, err.Error(), plan[2].String())
	assert.Contains(t, said.String(), "71 of 72 runs are left, and 5 start now.")
}

// Only folders that the runner made are deleted, and one that it closed can be read.
func TestRunFolder(t *testing.T) {
	assert.True(t, isRunFolder("/home/dev/.agent-eval/claude-eval-abc"))
	assert.True(t, isRunFolder("/private/tmp/e-abc"))
	for _, dir := range []string{".", "/", "/private/tmp", "/home/dev/e-commerce"} {
		assert.False(t, isRunFolder(dir), dir)
	}
	open, closed := t.TempDir(), filepath.Join(t.TempDir(), "run")
	home, err := homeOf(open)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(open, "home"), home)
	sealed := filepath.Join(closed, "sealed")
	require.NoError(t, writeFile(filepath.Join(sealed, "home", "cwd", "a.txt"), []byte("a")))
	require.NoError(t, errors.Join(os.Chmod(sealed, 0), os.Chmod(closed, 0o500)))
	home, err = homeOf(closed)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(home, "cwd", "a.txt"))
	remove(closed)
	assert.NoDirExists(t, closed)
}
