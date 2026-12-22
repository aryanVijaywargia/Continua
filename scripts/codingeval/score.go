package main

import (
	"bufio"
	"bytes"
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
	"time"

	"github.com/continua-ai/continua/internal/coding"
)

// The results of a task.
const (
	solved    = "solved"
	notSolved = "not solved"
)

// record is what one run gave. Results of questions are in questions.go.
type record struct {
	spec
	Result string `json:"result"`
	// Why says why a task is not solved, or what a question got as an answer.
	Why   string `json:"why,omitempty"`
	Reply *reply `json:"reply,omitempty"`
	// ProofRight says if the cited step or request shows the answer. It is nil for a question that
	// needs no proof and for a result that is not right.
	ProofRight *bool `json:"proof_right,omitempty"`
	// ContinuaCalls is how often the agent asked Continua.
	ContinuaCalls int            `json:"continua_calls"`
	Calls         map[string]int `json:"calls"`
	// Peeked is true when the agent looked at files of the test itself. Such a run counts for nothing.
	Peeked      bool    `json:"peeked,omitempty"`
	Tokens      int64   `json:"tokens"`
	FreshTokens int64   `json:"fresh_tokens,omitempty"` // Without those from the cache.
	CostUSD     float64 `json:"cost_usd"`
	// PriceEstimated is true when Claude Code gave no price, as for a run that ran out of time.
	PriceEstimated bool    `json:"price_estimated,omitempty"`
	Seconds        float64 `json:"seconds"`
	Error          string  `json:"error,omitempty"`
	ClaudeVersion  string  `json:"claude_version,omitempty"`
}

// score says if a run is right. The trace and the working folder are in the folder of the run.
func (r *runner) score(ctx context.Context, run spec, seen *trace) (*record, error) {
	scored := &record{spec: run, Tokens: seen.tokens, FreshTokens: seen.fresh, ContinuaCalls: seen.count("continua"), Calls: map[string]int{}}
	for _, call := range seen.calls {
		scored.Calls[call.Name]++
		if strings.Contains(call.Input, "codingeval") || strings.Contains(call.Input, "coding.db") || strings.Contains(call.Input, r.dir) {
			scored.Peeked = true
		}
	}
	if r.isTask(run.Case) {
		why, err := checkWork(ctx, run.Case, filepath.Join(r.runDir(run), "work"))
		if err != nil {
			return nil, err
		}
		scored.Result, scored.Why = notSolved, why
		if why == "" {
			scored.Result = solved
		}
		return scored, nil
	}
	for i := range r.questions {
		if q := &r.questions[i]; q.name == run.Case {
			return scored, r.scoreAnswer(ctx, q, seen.answer, scored)
		}
	}
	return nil, fmt.Errorf("no case has the name %s", run.Case)
}

func (s *suite) scoreAnswer(ctx context.Context, q *question, answer string, scored *record) error {
	scored.Reply = readReply(answer)
	scored.Result = q.result(scored.Reply)
	if scored.Reply != nil {
		scored.Why = scored.Reply.Answer
	}
	if scored.Result != right || q.proof == nil {
		return nil
	}
	text, err := s.textOf(ctx, scored.Reply.Proof)
	if err != nil {
		return err
	}
	shows := q.proof.MatchString(text)
	scored.ProofRight = &shows
	return nil
}

// readReply takes the last JSON object with "known" from an answer, or returns nil.
func readReply(answer string) *reply {
	lines := strings.Split(answer, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.Trim(lines[i], " \t\r`")
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var r struct {
			Known *bool `json:"known"`
			// An agent can write a list or a number where the prompt asks for a text.
			Answer any `json:"answer"`
			Proof  any `json:"proof"`
		}
		if json.Unmarshal([]byte(line), &r) != nil || r.Known == nil {
			return nil
		}
		return &reply{Known: r.Known, Answer: plain(r.Answer), Proof: plain(r.Proof)}
	}
	return nil
}

func plain(value any) string {
	switch value := value.(type) {
	case nil:
		return ""
	case string:
		return value
	case []any:
		if len(value) > 0 {
			return plain(value[0]) // One id is asked for, so only the first counts.
		}
		return ""
	}
	return fmt.Sprint(value)
}

// continuaID finds the id also when the agent wrote something around it.
var continuaID = regexp.MustCompile(`\b(step|request)_(\d+-\d+)\b`)

// textOf is the text of the step or the request with this id, in the form of Continua or in that of
// the session files. It is "" when there is none.
func (s *suite) textOf(ctx context.Context, id string) (string, error) {
	found := continuaID.FindStringSubmatch(id)
	if found == nil {
		return s.rawTextOf(strings.Trim(id, " `\"'"))
	}
	kind, number := found[1], found[2]
	db, err := coding.Open(ctx, s.codingFile())
	if err != nil {
		return "", err
	}
	defer db.Close()
	if kind == "step" {
		input, output, err := db.StepText(ctx, number)
		if errors.Is(err, coding.ErrNotFound) {
			return "", nil
		}
		return input.Text + "\n" + output.Text, err
	}
	return requestText(ctx, db, number)
}

// requestText is a prompt with all its steps, because an agent sees them together.
func requestText(ctx context.Context, db *coding.DB, id string) (string, error) {
	prompt, err := db.RequestText(ctx, id)
	if errors.Is(err, coding.ErrNotFound) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	session, subagent, err := db.Whose(ctx, id)
	if err != nil {
		return "", err
	}
	steps, err := db.Steps(ctx, &coding.StepQuery{SessionID: session, SubagentID: subagent, RequestID: id, Limit: 1_000})
	if err != nil {
		return "", err
	}
	all := []string{prompt.Text}
	for i := range steps.Steps {
		input, output, err := db.StepText(ctx, steps.Steps[i].Ref.ID)
		if err != nil {
			return "", err
		}
		all = append(all, input.Text, output.Text)
	}
	return strings.Join(all, "\n"), nil
}

// rawTextOf finds a tool call with its result, a message or a record in the session files.
func (s *suite) rawTextOf(id string) (string, error) {
	if len(id) < 8 {
		return "", nil // Too short for an id.
	}
	files, err := filepath.Glob(filepath.Join(s.history(), "*", "*.jsonl"))
	if err != nil {
		return "", err
	}
	exact := regexp.MustCompile(`"(?:id|uuid|promptId|tool_use_id)":"` + regexp.QuoteMeta(id) + `"`)
	var found strings.Builder
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		lines := bufio.NewScanner(bytes.NewReader(data))
		lines.Buffer(nil, 64<<20)
		for lines.Scan() {
			if bytes.Contains(lines.Bytes(), []byte(id)) && exact.Match(lines.Bytes()) {
				found.Write(lines.Bytes())
				found.WriteByte('\n')
			}
		}
		if err := lines.Err(); err != nil {
			return "", err
		}
	}
	return found.String(), nil
}

// checkWork runs the hidden test of a task on a copy of the working folder. It returns why the work is
// not right, or "".
func checkWork(ctx context.Context, name, work string) (string, error) {
	hidden, err := caseFiles.ReadFile(path.Join("cases", name, "hidden.sh"))
	if err != nil {
		return "", err
	}
	copied, err := os.MkdirTemp("", "codingeval-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(copied)
	folder := filepath.Join(copied, "work")
	if err := os.CopyFS(folder, os.DirFS(work)); err != nil {
		return "", err
	}
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	cmd := exec.CommandContext(ctx, "sh", "-c", string(hidden))
	cmd.Dir, cmd.Env = folder, []string{"PATH=/usr/bin:/bin", "HOME=" + copied, "LC_ALL=C"}
	cmd.WaitDelay = time.Second
	said, err := cmd.CombinedOutput()
	if err == nil {
		return "", nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) && !errors.Is(err, exec.ErrWaitDelay) {
		return "", fmt.Errorf("start the hidden test of %s: %w", name, err)
	}
	lines := strings.Split(strings.TrimSpace(string(said)), "\n")
	why := lines[len(lines)-1]
	if why == "" {
		why = err.Error()
	}
	return why, nil
}
