package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
)

// spec is one agent run. Number is 1 for the first run of its case and arm.
type spec struct {
	Arm    string `json:"arm"`
	Case   string `json:"case"`
	Number int    `json:"number"`
}

func (r spec) String() string { return fmt.Sprintf("%s-%s-%d", r.Case, r.Arm, r.Number) }

// plan lists all runs in the order in which they start. The first two show what a question and a
// task cost. The arms take turns, so that a slow hour hits all of them.
func (s *suite) plan() []spec {
	var all []spec
	add := func(number, at int, name string, arms ...string) {
		for i := range arms {
			all = append(all, spec{Arm: arms[(i+at+number)%len(arms)], Case: name, Number: number})
		}
	}
	arms := func(number int, isTask bool) []string {
		return slices.DeleteFunc([]string{armNothing, armFiles, armContinua}, func(arm string) bool { return number > s.runsOf(arm, isTask) })
	}
	for number := 1; number <= 3; number++ {
		for i := range s.questions {
			add(number, i, s.questions[i].name, arms(number, false)...)
		}
		for i := range s.tasks {
			add(number, i, s.tasks[i].name, arms(number, true)...)
		}
	}
	first := []spec{{armContinua, s.questions[0].name, 1}, {armContinua, s.tasks[0].name, 1}}
	all = slices.DeleteFunc(all, func(r spec) bool { return slices.Contains(first, r) })
	return slices.Concat(first, all)
}

// runner starts `claude plugin eval` once for each run and keeps what the scorer needs.
type runner struct {
	*suite
	claude, model string
	// env is the environment of the runs.
	env []string
	out io.Writer
}

func (r *runner) runDir(run spec) string { return filepath.Join(r.dir, "runs", run.String()) }

// runAll does the runs that have no result yet, at most limit of them, and some at a time. After one
// that says nothing about the agent, such as one that hit a usage limit, it starts no other, but the
// ones that go on can end: they are paid for.
func (r *runner) runAll(ctx context.Context, limit, atOnce int) error {
	var left []spec
	for _, run := range r.plan() {
		if done, err := r.record(run); err != nil {
			return err
		} else if done == nil || done.Peeked {
			left = append(left, run)
		}
	}
	fmt.Fprintf(r.out, "%d of %d runs are left, and %d start now.\n", len(left), len(r.plan()), min(limit, len(left)))
	left = left[:min(limit, len(left))]

	next := make(chan spec)
	broken := make(chan struct{})
	var mu sync.Mutex
	var failed error
	var workers sync.WaitGroup
	for range max(1, atOnce) {
		workers.Go(func() {
			for run := range next {
				if err := r.runOne(ctx, run); err != nil {
					mu.Lock()
					if failed == nil {
						close(broken)
					}
					failed = errors.Join(failed, fmt.Errorf("%s: %w", run, err))
					mu.Unlock()
				}
			}
		})
	}
start:
	for _, run := range left {
		select { // Without this one, a worker that waits could win against broken below.
		case <-broken:
			break start
		default:
		}
		select {
		case next <- run:
		case <-broken:
			break start
		case <-ctx.Done():
			break start
		}
	}
	close(next)
	workers.Wait()
	return errors.Join(failed, ctx.Err())
}

// evalResult is the part of the result of `claude plugin eval` that the runner reads.
type evalResult struct {
	ClaudeVersion string `json:"claudeVersion"`
	Cases         []struct {
		Arms struct {
			With []struct {
				Error     string  `json:"error"`
				TracePath string  `json:"tracePath"`
				CostUSD   float64 `json:"costUsd"`
				Seconds   float64 `json:"durationSeconds"`
			} `json:"with"`
		} `json:"arms"`
	} `json:"cases"`
}

func (r *runner) args(run spec, result string) []string {
	var more []string
	if r.isTask(run.Case) {
		more = append(more, "Write", "Edit")
	}
	if run.Arm == armContinua {
		more = append(more, "mcp__plugin_continua_continua__*")
	}
	return slices.Concat([]string{
		"plugin", "eval", r.arm(run.Arm), "--case", run.Case, "--runs", "1", "--model", r.model,
		"--ablation", "none", "--mocks", "off", "--scaffold", "--trust-plugin", "--keep-temp", "--no-publish", "--threshold", "0",
		"--output-dir", filepath.Join(r.runDir(run), "report"), "--json", result, "--disallow-tools", "Agent", "--allow-tools", "Bash",
	}, more)
}

func (s *suite) isTask(name string) bool {
	for i := range s.tasks {
		if s.tasks[i].name == name {
			return true
		}
	}
	return false
}

func (r *runner) runOne(ctx context.Context, run spec) error {
	dir := r.runDir(run)
	remove(dir) // What a run that stopped half way left.
	if err := errors.Join(os.MkdirAll(filepath.Dir(dir), 0o755), os.Mkdir(dir, 0o755)); err != nil {
		return err
	}
	raw := filepath.Join(dir, "eval.json")
	cmd := exec.CommandContext(ctx, r.claude, r.args(run, raw)...)
	home := filepath.Join(dir, "home")
	if run.Arm == armContinua {
		if err := os.CopyFS(home, os.DirFS(r.home())); err != nil {
			return err
		}
		defer remove(home)
	}
	cmd.Env = append(slices.Clone(r.env), "EVAL_HOME="+home)
	stopWithChildren(cmd)
	var said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &said
	runErr := cmd.Run()
	data, err := os.ReadFile(raw)
	if err != nil {
		return fmt.Errorf("claude plugin eval gave no result: %w: %s", errors.Join(runErr, err), last(said.String(), 2_000))
	}
	var result evalResult
	if err := json.Unmarshal(data, &result); err != nil {
		return fmt.Errorf("read %s: %w", raw, err)
	}
	if len(result.Cases) != 1 || len(result.Cases[0].Arms.With) != 1 {
		return fmt.Errorf("claude plugin eval did not do just one run: %s", last(said.String(), 2_000))
	}
	one := result.Cases[0].Arms.With[0]
	ended := filepath.Dir(filepath.Dir(one.TracePath))
	if !isRunFolder(ended) {
		return fmt.Errorf("the run has an unknown folder: %s", one.TracePath)
	}
	defer remove(ended)
	// Another agent can still run. It can't read the results, so the folder goes there first.
	temp := filepath.Join(dir, "ended")
	defer remove(temp)
	if err := errors.Join(os.Chmod(ended, 0o700), os.Rename(ended, temp)); err != nil { //nolint:gosec // A folder needs the x bit.
		return fmt.Errorf("move the folder of the run: %w", err)
	}
	agentHome, err := homeOf(temp)
	if err != nil {
		return fmt.Errorf("open the folder of the run: %w", err)
	}
	remove(filepath.Join(agentHome, "cwd", rawFolder)) // A copy of the large history that is here already.
	if err := os.CopyFS(filepath.Join(dir, "work"), os.DirFS(filepath.Join(agentHome, "cwd"))); err != nil {
		return fmt.Errorf("keep the working folder: %w", err)
	}
	trace, err := os.ReadFile(filepath.Join(temp, "out", filepath.Base(one.TracePath)))
	if err != nil {
		return fmt.Errorf("the run did not start: %s: %w", one.Error, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "trace.jsonl"), trace, 0o644); err != nil {
		return err
	}
	seen, err := readTrace(bytes.NewReader(trace))
	if err != nil {
		return err
	}
	if !seen.ended && !strings.Contains(one.Error, "timed out") {
		seen.outside = cmp.Or(seen.outside, "Claude Code stopped in the middle")
	}
	if seen.outside != "" {
		return fmt.Errorf("the run stopped for a reason outside the agent: %s (%s)", seen.outside, one.Error)
	}
	if run.Arm == armContinua && !seen.hasServer {
		return errors.New("the MCP server of Continua did not start in the run")
	}
	scored, err := r.score(ctx, run, seen)
	if err != nil {
		return err
	}
	scored.Error, scored.CostUSD, scored.Seconds, scored.ClaudeVersion = one.Error, one.CostUSD, one.Seconds, result.ClaudeVersion
	if one.CostUSD == 0 && seen.tokens > 0 {
		scored.CostUSD, scored.PriceEstimated = seen.price(), true // No run was free.
	}
	if err := writeJSON(filepath.Join(dir, "result.json"), scored); err != nil {
		return err
	}
	fmt.Fprintf(r.out, "%-28s %-10s %7d tokens  $%.2f  %3.0f s  %d calls, %d of them to Continua%s\n",
		run, scored.Result, scored.Tokens, scored.CostUSD, scored.Seconds, seen.count(""), scored.ContinuaCalls, cmp.Or(also(scored.Why), also(scored.Error)))
	return nil
}

func also(s string) string {
	if s == "" {
		return ""
	}
	return "  (" + strings.TrimSpace(s) + ")"
}

// isRunFolder reports whether claude plugin eval made this folder for a run. Everything else stays
// where it is, because the folder of a run is deleted in the end.
func isRunFolder(dir string) bool {
	name := filepath.Base(dir)
	return strings.HasPrefix(name, "claude-eval-") ||
		strings.HasPrefix(name, "e-") && filepath.Dir(dir) == "/private/tmp" // On a Mac.
}

// homeOf returns the home folder that the agent had in a run that ended. On a Mac the runner moves
// it to a folder that nobody can open.
func homeOf(temp string) (string, error) {
	sealed := filepath.Join(temp, "sealed")
	switch err := os.Chmod(sealed, 0o700); { //nolint:gosec // A folder needs the x bit.
	case errors.Is(err, fs.ErrNotExist):
		return filepath.Join(temp, "home"), nil
	case err != nil:
		return "", err
	}
	return filepath.Join(sealed, "home"), nil
}

// remove deletes the folder of a run, parts of which the runner made read-only.
func remove(dir string) {
	//nolint:errcheck // What can't be opened stays, and RemoveAll says so below.
	filepath.WalkDir(dir, func(path string, entry os.DirEntry, _ error) error {
		if entry != nil && entry.IsDir() {
			return os.Chmod(path, 0o700) //nolint:gosec // A folder needs the x bit.
		}
		return nil
	})
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintln(os.Stderr, "could not remove the folder of a run:", err)
	}
}

// tempDir is a folder for the runs, or "" for the usual one. On Linux the runner can't let a shell
// write below /tmp, and the sockets of its sandbox need a short path.
func tempDir() (string, error) {
	if runtime.GOOS != "linux" {
		return "", nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, ".agent-eval")
	return dir, os.MkdirAll(dir, 0o755)
}

func last(s string, n int) string { return s[max(0, len(s)-n):] }
