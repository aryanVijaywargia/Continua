package skilltest

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/coding/standin"
)

// ErrNotTried is for checks that could not be tried, so that nobody knows if a run can do them.
var ErrNotTried = errors.New("the checks could not be tried")

// ErrNoStart is ErrNotTried when Claude Code ran none of the checks. When it does that for each task, it can't do the runs either.
var ErrNoStart = errors.New("Claude Code did not work") //nolint:staticcheck // ST1005: a name.

// Try runs commands as an agent in this run would, behind the same lock, and asks no model: Claude Code gets its orders
// from a script on this machine. It does not know the sign-in of the person, so it could not ask one either.
// The calls of the attempt are the commands. When its End is EndTime they took too long, and the last one says nothing.
func Try(ctx context.Context, job *Job, lines []string) (*Attempt, error) {
	if job.Lock.Person.server != "" {
		return nil, fmt.Errorf("%w: %s says which server Claude Code asks", ErrNotTried, job.Lock.Person.server)
	}
	const longest = 600_000 // Milliseconds, the most that the tool takes. The limit of the job ends it before.
	steps := make([]standin.Step, len(lines))
	for i, line := range lines {
		steps[i] = standin.Step{Tool: "Bash", Input: map[string]any{"command": line, "description": "Try a check", "timeout": longest}}
	}
	script, err := standin.Start(steps...)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotTried, err)
	}
	defer script.Close()
	j, lock := *job, *job.Lock
	lock.variables = map[string]string{"ANTHROPIC_BASE_URL": script.URL, "ANTHROPIC_API_KEY": standin.Key, "ANTHROPIC_AUTH_TOKEN": "", "ANTHROPIC_CUSTOM_HEADERS": ""}
	for _, name := range []string{"settings.json", "settings.local.json"} { // A project can choose another server for its agents.
		project, err := readSettings(filepath.Join(lock.Run, ".claude", name))
		if err != nil {
			return nil, err
		}
		for variable := range project.Env {
			if _, isOurs := lock.variables[variable]; !isOurs && choosesServer(variable) {
				lock.variables[variable] = ""
			}
		}
	}
	j.Lock, j.script, j.Model, j.Expect.Model = &lock, script.URL, standin.Model, standin.Model
	j.Prompt, j.MaxTurns = "Try the checks.", len(lines)+1
	a, err := j.Start(ctx)
	switch {
	case err != nil:
		return nil, err
	case a.End == EndTime && a.Turns == 0:
		return nil, fmt.Errorf("%w: %w: it did not start in time", ErrNotTried, ErrNoStart)
	case a.End != EndTime && a.Broken != "" && a.Broken != SawSecret, a.End != EndTime && len(a.Calls) < len(lines):
		why := strings.TrimSpace(string(a.Broken) + " " + a.Why)
		if len(a.Calls) == 0 || a.Broken == NotLocked || a.Broken == Refused { // Refused is for all of them.
			return nil, fmt.Errorf("%w: %w: it did not run them (%s)", ErrNotTried, ErrNoStart, why)
		}
		return nil, fmt.Errorf("%w: Claude Code did not run all of them (%s)", ErrNotTried, why)
	}
	return a, nil
}

// choosesServer reports whether Claude Code asks another server for the model because of a variable.
func choosesServer(variable string) bool {
	return variable == "ANTHROPIC_BASE_URL" || variable == "ANTHROPIC_UNIX_SOCKET" ||
		strings.HasPrefix(variable, "CLAUDE_CODE_USE_") && variable != "CLAUDE_CODE_USE_POWERSHELL_TOOL"
}

// withScript takes away what leads to the real model: the sign-in, the settings of the person, and the way out.
func withScript(variables []string, address, config string) []string {
	variables = slices.DeleteFunc(variables, func(variable string) bool {
		name, _, _ := strings.Cut(variable, "=")
		return slices.Contains(signIn, name) || strings.HasSuffix(name, "_PROXY") || name == "CLAUDE_CONFIG_DIR"
	})
	return append(variables, "CLAUDE_CONFIG_DIR="+config, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "NO_PROXY=*", "ANTHROPIC_BASE_URL="+address, "ANTHROPIC_API_KEY="+standin.Key)
}
