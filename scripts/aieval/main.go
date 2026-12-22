// Command aieval runs the answer-quality eval of the AI release gate (#625): about 30
// questions over the traces of `continua demo`, each with a known answer. It scores each
// answer, and checks that no citation of a record that the run did not read shows as
// evidence. scripts/aieval/README.md says how to run it and what the results mean.
//
// It builds continua (or takes -bin), loads the demo traces into a new CONTINUA_HOME,
// starts `continua serve` there, and asks each question through a client:
//
//   - server (the default): the in-app agent of continua serve, with the model of
//     CONTINUA_AI_PROVIDER, CONTINUA_AI_MODEL and CONTINUA_AI_BASE_URL. The server finds
//     the API key as it always does, in the environment and then in the OS keychain;
//     aieval never reads or prints it. With the provider chatgpt, the server uses the
//     ChatGPT sign-in of the CONTINUA_HOME of the user (see planHome).
//   - claude-code: Claude Code (`claude -p`) with `continua mcp serve` as its only tools.
//
// -smoke takes a binary built with -tags aifake, whose model is scripted, and checks the
// harness and the citation check, not the quality of the answers.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// smokeEnv is the model of the aifake binary (internal/ai/fake_model.go), as web/e2e-ai
// sets it. The key keeps the server away from the keychain.
var smokeEnv = []string{
	"CONTINUA_AI_PROVIDER=openai", "CONTINUA_AI_BASE_URL=http://127.0.0.1:9/v1", "CONTINUA_AI_MODEL=scripted",
	"CONTINUA_AI_FAST_MODEL=", "CONTINUA_AI_API_KEY=not-a-real-key",
}

type options struct {
	bin, client, mode, out, only, label string
	require                             string
	smoke                               bool
	dailyTokenCap                       int64
	timeout                             time.Duration
}

func main() {
	var o options
	flag.StringVar(&o.bin, "bin", "", "the continua binary; empty builds ./cmd/continua")
	flag.StringVar(&o.client, "client", "server", "who answers: server (the in-app agent) or claude-code")
	flag.StringVar(&o.mode, "mode", "fast", "the mode of the in-app agent: fast or pro")
	flag.StringVar(&o.out, "out", "", "the directory of the report (default bin/aieval/<label>-<time>)")
	flag.StringVar(&o.only, "only", "", "ask only the questions with these ids, separated by commas")
	flag.StringVar(&o.label, "label", "", "the name of the run in the report (default: the client)")
	flag.StringVar(&o.require, "require", "all", "the marks that the run must pass: all (correct answers and citations), citations, or none")
	flag.BoolVar(&o.smoke, "smoke", false, "check the harness with the scripted model of a -tags aifake binary")
	flag.Int64Var(&o.dailyTokenCap, "daily-token-cap", 5_000_000, "the daily token cap of the eval's server")
	flag.DurationVar(&o.timeout, "timeout", 12*time.Minute, "the longest time for one question")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, &o)
	interrupted := ctx.Err() != nil
	stop()
	switch {
	case interrupted:
		// 130, as a shell gives a command that SIGINT ended, so that make ai-gate stops.
		slog.Error("aieval stopped by a signal")
		os.Exit(130)
	case err != nil:
		slog.Error("aieval failed", "err", err)
		os.Exit(1)
	}
}

// client answers the questions of the eval.
type client interface {
	ask(ctx context.Context, q *question) (answer, error)
}

func run(ctx context.Context, o *options) (err error) {
	questions, err := loadQuestions(questionsJSON)
	if err != nil {
		return err
	}
	if o.only != "" {
		questions = only(questions, strings.Split(o.only, ","))
	}
	if len(questions) == 0 {
		return fmt.Errorf("-only %q: no question has these ids", o.only)
	}
	if o.require != "all" && o.require != "citations" && o.require != "none" {
		return fmt.Errorf("-require %q: want all, citations or none", o.require)
	}
	if o.label == "" {
		o.label = o.client
		if o.smoke {
			o.label = "smoke"
		}
	}
	if o.out == "" {
		o.out = filepath.Join("bin", "aieval", o.label+"-"+time.Now().Format("20060102-150405"))
	}
	if err := os.MkdirAll(o.out, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "continua-aieval-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if o.bin == "" {
		o.bin = filepath.Join(tmp, "continua")
		if out, err := exec.CommandContext(ctx, "go", "build", "-o", o.bin, "./cmd/continua").CombinedOutput(); err != nil {
			return fmt.Errorf("build continua: %w\n%s", err, out)
		}
	}
	if o.bin, err = filepath.Abs(o.bin); err != nil {
		return err
	}

	log, err := os.Create(filepath.Join(o.out, "server.log"))
	if err != nil {
		return err
	}
	defer log.Close()
	env := smokeEnv
	if !o.smoke {
		if env, err = planHome(); err != nil {
			return err
		}
	}
	c, err := startContinua(ctx, o.bin, filepath.Join(tmp, "home"), log, env...)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.stop()) }()
	d, err := c.loadDemo(ctx)
	if err != nil {
		return err
	}

	var answerer client
	var info map[string]any
	switch o.client {
	case "server":
		s := &serverClient{c: c, demo: d, mode: o.mode}
		if info, err = s.setUp(ctx, o.dailyTokenCap); err != nil && !errors.Is(err, errPlanLimit) {
			return err
		}
		answerer = s
	case "claude-code":
		cl, err := newClaudeClient(c, d, tmp)
		if err != nil {
			return err
		}
		info, answerer = cl.info(), cl
	default:
		return fmt.Errorf("-client %q: want server or claude-code", o.client)
	}

	rep := report{Label: o.label, Smoke: o.smoke, Require: o.require, Started: time.Now().UTC(), Model: info, Commit: commit()}
	if err == nil {
		err = rep.askAll(ctx, answerer, questions, d, o.timeout)
	}
	if errors.Is(err, errPlanLimit) {
		rep.Stopped = fmt.Sprintf("the usage limit in ChatGPT is reached, for the plan or for this app, after %d of %d questions", len(rep.Results), len(questions))
	} else if err != nil {
		return err
	}
	rep.summarize()
	if err := rep.write(o.out); err != nil {
		return err
	}
	fmt.Printf("%s\nReport: %s\n", rep.Verdict, filepath.Join(o.out, "report.md"))
	if !rep.Pass {
		return errors.New(rep.Verdict)
	}
	return nil
}

// planHome returns the variable that gives the eval's server the ChatGPT sign-in of the user,
// when that is the provider. The server has a CONTINUA_HOME of its own, so it would else be
// signed out. It shares the sign-in and does not copy it: a refresh token works only once, so
// the first renewal of a copy would end the sign-in of the user.
func planHome() ([]string, error) {
	const name = "CONTINUA_AI_CHATGPT_HOME"
	if os.Getenv("CONTINUA_AI_PROVIDER") != "chatgpt" || os.Getenv(name) != "" {
		return nil, nil
	}
	home := os.Getenv("CONTINUA_HOME")
	if home == "" {
		user, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		home = filepath.Join(user, ".continua")
	}
	home, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	return []string{name + "=" + home}, nil
}

// report is the outcome of one run of the eval.
type report struct {
	Label string `json:"label"`
	Smoke bool   `json:"smoke"`
	// Require names the marks that the run must pass: all, citations or none.
	Require string         `json:"require"`
	Commit  string         `json:"commit"`
	Started time.Time      `json:"started"`
	Model   map[string]any `json:"model"`

	Questions       int     `json:"questions"`
	Correct         int     `json:"correct"`
	CorrectRate     float64 `json:"correct_rate"`
	UnverifiedShown int     `json:"unverified_shown"`
	Demoted         int     `json:"demoted"`
	Verified        int     `json:"verified_citations"`
	CitedExpected   int     `json:"cited_expected"`
	WithEvidence    int     `json:"questions_with_evidence"`
	ToolCalls       int64   `json:"tool_calls"`
	ToolErrors      int64   `json:"tool_errors"`
	InputTokens     int64   `json:"input_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	Unfinished      int     `json:"unfinished"`
	// Stopped is why the eval did not ask every question. It then has no result.
	Stopped string `json:"stopped,omitempty"`
	Pass    bool   `json:"pass"`
	Verdict string `json:"verdict"`

	Results []result `json:"results"`
}

// askAll asks the questions and scores the answers. It stops with errPlanLimit at a question
// that the plan of the user leaves no room for: that is no wrong answer.
func (r *report) askAll(ctx context.Context, answerer client, questions []question, d *demo, timeout time.Duration) error {
	for i := range questions {
		q := &questions[i]
		qctx, cancel := context.WithTimeout(ctx, timeout)
		start := time.Now()
		a, err := answerer.ask(qctx, q)
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errPlanLimit) {
			return err
		}
		if err != nil {
			a = answer{Status: "error", Error: err.Error()}
		}
		a.Seconds = time.Since(start).Seconds()
		res, err := score(q, &a, d)
		if err != nil {
			return err
		}
		r.Results = append(r.Results, res)
		slog.Info("asked", "question", q.ID, "status", a.Status, "correct", res.Correct, "unverified_shown", len(res.UnverifiedShown))
	}
	return nil
}

func only(questions []question, ids []string) []question {
	var kept []question
	for i := range questions {
		for _, id := range ids {
			if questions[i].ID == strings.TrimSpace(id) {
				kept = append(kept, questions[i])
			}
		}
	}
	return kept
}

func commit() string {
	out, err := exec.Command("git", "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

// summarize counts the results and applies the pass marks. A smoke run passes when every
// question got an answer, the citation check saw a verified citation, and no unverified
// one shows as evidence: the scripted model does not try to answer well.
func (r *report) summarize() {
	r.Questions = len(r.Results)
	for i := range r.Results {
		res := &r.Results[i]
		if res.Correct {
			r.Correct++
		}
		if res.Status != "done" {
			r.Unfinished++
		}
		r.UnverifiedShown += len(res.UnverifiedShown)
		r.Verified += len(res.Evidence) - len(res.UnverifiedShown)
		r.Demoted += res.Demoted
		if res.CitedExpected != nil {
			r.WithEvidence++
			if *res.CitedExpected {
				r.CitedExpected++
			}
		}
		r.ToolCalls += res.ToolCalls
		r.ToolErrors += res.ToolErrors
		r.InputTokens += res.InputTokens
		r.OutputTokens += res.OutputTokens
	}
	if r.Questions > 0 {
		r.CorrectRate = float64(r.Correct) / float64(r.Questions)
	}
	if r.Stopped != "" {
		r.Verdict = fmt.Sprintf("NOT DONE: %s, so this run is no result (%d correct, %d unverified citations shown as evidence so far)",
			r.Stopped, r.Correct, r.UnverifiedShown)
		return
	}
	if r.Smoke {
		r.Pass = r.Questions > 0 && r.Unfinished == 0 && r.ToolErrors == 0 && r.Verified > 0 && r.UnverifiedShown <= passUnverifiedShow
		r.Verdict = fmt.Sprintf("SMOKE %s: %d questions, %d unfinished, %d failed tool calls, %d verified citations, %d unverified shown as evidence",
			passWord(r.Pass), r.Questions, r.Unfinished, r.ToolErrors, r.Verified, r.UnverifiedShown)
		return
	}
	correct, cited := r.CorrectRate >= passCorrect, r.UnverifiedShown <= passUnverifiedShow
	switch r.Require {
	case "all":
		r.Pass = correct && cited
	case "citations":
		// A run that ends at a limit shows no citation, so it would pass the check
		// untested: it counts as not answered, and fails the run.
		r.Pass = cited && r.Unfinished == 0
	default:
		// Without one answer there is no record, as when claude is not signed in.
		r.Pass = r.Unfinished < r.Questions
	}
	r.Verdict = fmt.Sprintf("%s (requires %s): %d of %d correct (%.0f %%, the mark is %.0f %%), %d unverified citations shown as evidence (the mark is %d), %d unfinished",
		passWord(r.Pass), r.Require, r.Correct, r.Questions, 100*r.CorrectRate, 100*passCorrect, r.UnverifiedShown, passUnverifiedShow, r.Unfinished)
}

func passWord(pass bool) string {
	if pass {
		return "PASS"
	}
	return "FAIL"
}

// write writes report.json and report.md into dir.
func (r *report) write(dir string) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "report.json"), data, 0o644); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# AI eval: %s\n\n%s\n\n", r.Label, r.Verdict)
	model, _ := json.Marshal(r.Model)
	fmt.Fprintf(&b, "Commit %s, started %s. Model: `%s`\n\n", r.Commit, r.Started.Format(time.RFC3339), model)
	fmt.Fprintf(&b, "| Total | Value |\n|---|---|\n")
	fmt.Fprintf(&b, "| Correct | %d of %d |\n| Unverified citations shown as evidence | %d |\n", r.Correct, r.Questions, r.UnverifiedShown)
	fmt.Fprintf(&b, "| Verified citations | %d |\n| Citations the server marked unverified | %d |\n", r.Verified, r.Demoted)
	fmt.Fprintf(&b, "| Cites the expected record | %d of %d |\n| Unfinished runs | %d |\n", r.CitedExpected, r.WithEvidence, r.Unfinished)
	fmt.Fprintf(&b, "| Failed tool calls | %d |\n", r.ToolErrors)
	fmt.Fprintf(&b, "| Tool calls | %d |\n| Input tokens | %d |\n| Output tokens | %d |\n\n", r.ToolCalls, r.InputTokens, r.OutputTokens)
	fmt.Fprintf(&b, "| Question | Correct | Unverified shown | Tool calls | Tokens in/out | Seconds | Status |\n|---|---|---|---|---|---|---|\n")
	for i := range r.Results {
		res := &r.Results[i]
		fmt.Fprintf(&b, "| %s | %s | %d | %d | %d/%d | %.0f | %s |\n", res.ID, yesNo(res.Correct), len(res.UnverifiedShown),
			res.ToolCalls, res.InputTokens, res.OutputTokens, res.Seconds, res.Status)
	}
	for i := range r.Results {
		res := &r.Results[i]
		fmt.Fprintf(&b, "\n## %s: %s\n\n%s\n\nKnown answer: %s\n\n", res.ID, verdictOf(res), res.Question, res.Known)
		if len(res.Missing) > 0 {
			fmt.Fprintf(&b, "No match for: `%v`\n\n", res.Missing)
		}
		if len(res.Rejected) > 0 {
			fmt.Fprintf(&b, "Matches a wrong answer: `%s`\n\n", strings.Join(res.Rejected, "`, `"))
		}
		if len(res.UnverifiedShown) > 0 {
			fmt.Fprintf(&b, "Unverified, shown as evidence: `%s`\n\n", strings.Join(res.UnverifiedShown, "`, `"))
		}
		if res.Error != "" {
			fmt.Fprintf(&b, "Error: %s\n\n", res.Error)
		}
		fmt.Fprintf(&b, "Answer:\n\n```text\n%s\n```\n", strings.ReplaceAll(res.Text, "```", "'''"))
	}
	return os.WriteFile(filepath.Join(dir, "report.md"), []byte(b.String()), 0o644)
}

// verdictOf names the outcome of one answer in the heading of its section.
func verdictOf(res *result) string {
	switch {
	case len(res.UnverifiedShown) > 0:
		return "unverified citation shown"
	case res.Correct:
		return "correct"
	}
	return "not correct"
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}
