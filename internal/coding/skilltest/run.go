package skilltest

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Job is one run: one task, one side, one time.
type Job struct {
	// Claude is the program, with its full path.
	Claude string
	Model  string
	Prompt string
	Lock   *Lock
	// Out is a new folder for what the run says and its settings. It is not in the copy, where the agent could
	// read it.
	Out string
	// MaxTurns and Limit each stop the run. There is no limit in dollars: with one Claude Code tells the agent at
	// each step what is left, and then a dear skill would change how the agent works in another way than by itself.
	MaxTurns int
	Limit    time.Duration
	// OnlyOpening is above 0 for a run that only has to show whether the agent opens the skill. It stops when the
	// agent opens it, changes a file or used so many other tools.
	OnlyOpening int
	// Expect says what must be true in the run for its result to count.
	Expect Expect

	// script is the address of the script that answers in place of the model, or "".
	script string
}

// errStart is for a program that the computer can't start at all.
var errStart = errors.New("start Claude Code")

// Start does one run and reads what it did. An error means that there was none: the caller must not go on with
// the next one. A run that says nothing about the skill has the reason in Broken.
func (j *Job) Start(ctx context.Context) (*Attempt, error) {
	if err := j.Lock.Check(); err != nil {
		return nil, err
	}
	if isIn(j.Lock.Run, j.Out) {
		return nil, fmt.Errorf("%w: the output is in the folder of the run", ErrLock)
	}
	if !j.Expect.With && len(j.Expect.Lines) == 0 {
		return nil, fmt.Errorf("%w: the skill or the change has no line by which a run shows that it saw it", ErrLock)
	}
	temp, err := newTemp()
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(temp) }()
	settings, err := j.Lock.Settings(temp)
	if err != nil {
		return nil, err
	}
	if err := os.Mkdir(j.Out, 0o700); err != nil {
		return nil, fmt.Errorf("make a folder of the run: %w", err)
	}
	variables, err := j.variables(temp)
	if err != nil {
		return nil, fmt.Errorf("make the commands of the run: %w", err)
	}
	settingsName, outName := filepath.Join(j.Out, "settings.json"), filepath.Join(j.Out, "out.jsonl")
	if err := os.WriteFile(settingsName, settings, 0o600); err != nil {
		return nil, fmt.Errorf("write the settings of the run: %w", err)
	}
	out, err := os.OpenFile(outName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: in the new folder.
	if err != nil {
		return nil, fmt.Errorf("make the output of the run: %w", err)
	}
	defer func() { _ = out.Close() }()
	said, err := os.OpenFile(filepath.Join(j.Out, "err.txt"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: as above.
	if err != nil {
		return nil, fmt.Errorf("make the output of the run: %w", err)
	}
	defer func() { _ = said.Close() }()

	limited, stop := context.WithTimeout(ctx, j.Limit)
	defer stop()
	running, enough := context.WithCancel(limited)
	defer enough()
	watch := &watcher{to: out, r: newReading(&j.Expect), most: j.OnlyOpening, stop: enough}
	safeOut := &hider{to: watch, person: j.Lock.Person}
	safeSaid := &hider{to: said, person: j.Lock.Person}
	cmd := exec.CommandContext(running, j.Claude, //nolint:gosec // G204: the person's own Claude Code, without a shell.
		"--print", "--model", j.Model, "--output-format", "stream-json", "--verbose",
		"--permission-mode", "dontAsk", "--strict-mcp-config", "--tools", strings.Join(tools, ","), "--settings", settingsName, "--no-session-persistence",
		"--max-turns", strconv.Itoa(j.MaxTurns), "--", j.Prompt)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = j.Lock.Run, variables, safeOut, safeSaid
	StopWithChildren(cmd)
	began := time.Now()
	runErr := cmd.Run()
	took := time.Since(began)
	StopRest(cmd)
	if err := errors.Join(safeOut.flush(), safeSaid.flush()); err != nil {
		return nil, fmt.Errorf("write the output of the run: %w", err)
	}
	var exit *exec.ExitError
	if runErr != nil && running.Err() == nil && !errors.As(runErr, &exit) && !errors.Is(runErr, exec.ErrWaitDelay) {
		return nil, fmt.Errorf("%w: %w", errStart, runErr)
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("the person stopped the test: %w", ctx.Err())
	}
	if _, err := out.Seek(0, 0); err != nil {
		return nil, fmt.Errorf("read the output of the run: %w", err)
	}
	attempt, err := Read(out, &j.Expect)
	if err != nil {
		return nil, err
	}
	attempt.Took = took
	if attempt.Broken == Failed && attempt.Why == "" {
		attempt.Why = lastLine(filepath.Join(j.Out, "err.txt"))
	}
	if safeOut.wasThere || safeSaid.wasThere {
		attempt.Broken = SawSecret
	}
	switch {
	case attempt.Broken == SawSecret, attempt.End != "":
	case watch.r.costsMoney:
		attempt.stopped("")
	case watch.isDone:
		attempt.stopped(EndLooked)
	case limited.Err() != nil:
		attempt.stopped(EndTime)
	}
	return attempt, nil
}

//go:embed mktemp.sh
var mktemp []byte

// needsMktemp is true where the mktemp of the system goes past TMPDIR, into a folder that is closed for a run.
var needsMktemp = runtime.GOOS == "darwin"

// variables are those of the run. They can have a file that Claude Code reads before each command. It puts our mktemp
// and the programs of the supplies first: the PATH alone does not hold, because the files of the person's shell put theirs before it.
func (j *Job) variables(temp string) ([]string, error) {
	variables, first := environment(os.Environ(), temp), []string{}
	if j.script != "" {
		variables = withScript(variables, j.script, filepath.Join(j.Out, "config"))
	}
	if s := j.Lock.Supplies; s != nil {
		variables, first = append(variables, s.Variables...), append(first, s.Programs...)
		if len(s.pythons) > 0 { // The runs can't write beside its library, and would compile it at each start.
			variables = append(variables, "PYTHONPYCACHEPREFIX="+temp+"/python")
		}
	}
	if needsMktemp {
		programs := filepath.Join(temp, "bin")
		if err := os.Mkdir(programs, 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(programs, "mktemp"), mktemp, 0o700); err != nil { //nolint:gosec // G306: a program.
			return nil, err
		}
		first = append(first, programs)
	}
	first = slices.DeleteFunc(first, func(folder string) bool { return !canBeRule(folder) || strings.ContainsAny(folder, "\"$`:") })
	if len(first) == 0 {
		return variables, nil
	}
	before := filepath.Join(j.Out, "before.sh")
	if err := os.WriteFile(before, []byte("export PATH=\""+strings.Join(first, ":")+":$PATH\"\n"), 0o600); err != nil {
		return nil, err
	}
	return append(variables, "CLAUDE_ENV_FILE="+before), nil
}

// lastLine is what a program said at its end.
func lastLine(name string) string {
	data, err := os.ReadFile(name) //nolint:gosec // G304: written above.
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	return lines[len(lines)-1]
}

// newTemp makes the folder for the files that the commands of one run put away for a moment.
func newTemp() (string, error) {
	root, err := filepath.EvalSymlinks(tempRoots[0])
	if err != nil {
		return "", fmt.Errorf("make a folder of the run: %w", err)
	}
	temp, err := os.MkdirTemp(root, "c-")
	if err != nil {
		return "", fmt.Errorf("make a folder of the run: %w", err)
	}
	return temp, nil
}
