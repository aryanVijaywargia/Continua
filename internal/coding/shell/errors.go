package shell

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

// ErrorClass is a kind of error that has the same words with every program.
type ErrorClass string

// The classes. Permission is there so that nobody looks for a way around it.
const (
	Permission  ErrorClass = "permission"
	NotFound    ErrorClass = "not_found"
	UnknownFlag ErrorClass = "unknown_flag"
	NoSuchFile  ErrorClass = "no_such_file"
	NoMatch     ErrorClass = "no_match"
	Timeout     ErrorClass = "timeout"
)

// The exit codes that the shell and `timeout` give.
const (
	exitTimeout       = 124
	exitNotExecutable = 126
	exitNotFound      = 127
)

// permission has the words of a refusal. It is looked for first and in the whole output, so
// that no refusal gets another class.
var permission = regexp.MustCompile(`(?i)permission[ _]denied|operation not permitted|\bEACCES\b|\bEPERM\b|access ?denied|` +
	`permission to \S+ denied|not authorized|\bforbidden\b|not accessible by|host key verification failed|` +
	`\b(HTTP|error:) 403\b|read-only file system|sudo: a (password|terminal) is required`)

// classes are tried in this order.
var classes = []struct {
	class ErrorClass
	text  *regexp.Regexp
}{
	{Timeout, regexp.MustCompile(`(?i)\bcommand timed out\b|\boperation timed out\b|\bconnection timed out\b|\bETIMEDOUT\b`)},
	{NotFound, regexp.MustCompile(`(?i)command not found|^\S*sh: (\d+: |line \d+: )?\S+: not found$|missing script:|ERR_PNPM_NO_SCRIPT|no rule to make target|unknown command\b|no such command|This is not the tsc command you are looking for|could not determine executable to run|\b(program|executable|executable file) not found\b|is not a \w+ command|command "[^"]+" not found|no module named`)},
	{UnknownFlag, regexp.MustCompile(`(?i)unknown (shorthand )?(flag|option|argument)|unrecognized (option|argument)|(illegal|invalid) option|no such option|flag provided but not defined|unexpected argument '-`)},
	{NoMatch, regexp.MustCompile(`(?i)no matches found|did not match any file|no files matching|no tests? (found|matched)`)},
	{NoSuchFile, regexp.MustCompile(`(?i)no such file or directory|\bENOENT\b|cannot access '|can't open file|\bcd: .*: not a directory|cannot find the (file|path)`)},
}

// classLines is how many lines at each end of an output can have the error. What is between
// them is what the program worked on.
const classLines = 15

// ErrorClass says what kind of error a command had that the history marks as failed. It is
// empty for a command without a mark and for an error that has no class.
func (l *Line) ErrorClass(result Result) ErrorClass {
	if !result.Marked {
		return ""
	}
	if class := result.class(); class != "" {
		return class
	}
	// A search that finds nothing ends with 1 and says nothing.
	silent := strings.TrimSpace(result.Output) == ""
	if silent && slices.ContainsFunc(l.Commands, func(c Command) bool {
		return c.decides && (c.Program == "grep" || c.Program == "rg")
	}) {
		return NoMatch
	}
	return ""
}

// exitPipe is that of a program whose reader, such as `head`, had enough.
const exitPipe = 141

var (
	// harmless commands do not fail in a line that the shell understands, or say so with their name.
	harmless = []string{
		":", ".", "cd", "echo", "popd", "printf", "pushd", "pwd", "set", "shopt", "sleep", "source", "true", "umask", "unset",
	}
	// activates is the script of a Python environment. Any other script can fail without a word.
	activates = regexp.MustCompile(`(^|/)activate$`)
	// shellFails is an error of the shell itself, about a variable.
	shellFails = regexp.MustCompile(`(^|[\s:])(declare|export|local|readonly|typeset):|: (readonly variable|unbound variable|parameter (null or )?not set)$`)
	// zshStops is an error at which zsh leaves the whole line.
	zshStops = regexp.MustCompile(`^(\S*/)?(zsh|\(eval\))(:\d+)?: (no matches found: .*|\S* not found)$`)
	// startsAnother finds a program that only starts the one of the line, and that the shell does not find.
	startsAnother = func() *regexp.Regexp {
		names := strings.Join(slices.Sorted(maps.Keys(wrappers)), "|") + "|" + strings.Join(slices.Sorted(maps.Keys(runners)), "|")
		return regexp.MustCompile(`(^|[\s:])(` + names + `): (command )?not found$|command not found: (` + names + `)$`)
	}()
)

// MainFailed reports whether only the main command of the line can be why the history marks it as
// failed.
func (l *Line) MainFailed(result Result) bool {
	main := l.Main()
	if main == nil || !result.Marked || !main.decides || l.silent || result.ExitCode != nil && *result.ExitCode == exitPipe {
		return false
	}
	class, says := result.class(), outputEnds(result.Output)
	if slices.ContainsFunc(says, func(line string) bool {
		line = strings.TrimSpace(line)
		missing := startsAnother.FindStringSubmatch(line)
		return shellFails.MatchString(line) || len(l.Commands) > 1 && zshStops.MatchString(line) || len(missing) > 4 && missing[2]+missing[4] != main.Program
	}) {
		return false
	}
	for i := range l.Commands {
		c := &l.Commands[i]
		switch {
		// A line can end with `exit` before its main command, and with a trap after it.
		case c.hasToFail, c.Program == "exit", c.Program == "trap":
			return false
		case c != main && c.decides && (!c.isHarmless() || class == Timeout && c.Program == "sleep" || c.isNamedIn(says)):
			return false
		}
	}
	return true
}

// isHarmless is true for a command that hardly fails, and says so when it does.
func (c *Command) isHarmless() bool {
	switch {
	case c.hidesErrors, isFile(c.writesTo) && c.writesTo != "/dev/null":
		return false
	case c.Program == "." || c.Program == "source":
		return len(c.Args) == 1 && activates.MatchString(c.Args[0])
	}
	return c.shortens() || slices.Contains(harmless, c.Program)
}

// isNamedIn reports whether an error of the shell or of the command itself names it, or its script.
func (c *Command) isNamedIn(output []string) bool {
	names := regexp.QuoteMeta(c.Program)
	if len(c.Args) > 0 && activates.MatchString(c.Args[0]) {
		names += "|" + regexp.QuoteMeta(c.Args[0])
	}
	named := regexp.MustCompile(`(^|[\s:/])(` + names + `):`)
	return slices.ContainsFunc(output, named.MatchString)
}

func (r *Result) class() ErrorClass {
	if permission.MatchString(r.Output) {
		return Permission
	}
	if r.ExitCode != nil {
		switch *r.ExitCode {
		case exitTimeout:
			return Timeout
		case exitNotExecutable:
			return Permission
		case exitNotFound:
			return NotFound
		}
	}
	class, _ := errorLine(r.Output)
	return class
}

var (
	// namesError is a line that starts with the name of an error, as most programs print it.
	namesError = regexp.MustCompile(`(?i)^\W*([\w.$]*(error|exception)|fatal|panic)\s*:`)
	// saysWhy is in most other lines that say why a program failed.
	saysWhy = regexp.MustCompile(`(?i)\b(error|fail(ed|ure)?|fatal|panic|exception|cannot|can't|could not|couldn't|unable|invalid|expired|missing|denied|refused|rejected|required|not|want|expected)\b`)
	// saysOnly is a line that only says that it failed, or where.
	saysOnly = regexp.MustCompile(`(?i)^(make(\[\d+\])?: \*\*\*.*|(process exited with |command failed with )?exit (code|status):? \d+\.?|` +
		`npm (ERR!|error)( (code|errno|syscall|A complete log)\b.*)?|ELIFECYCLE.*|.*Command failed with exit code \d+\.?|` +
		`error: script "[^"]*" exited with code \d+|</?\w+>|FAIL(ED)?|at \S.*|File ".*", line \d+.*|\W*(\w+:?\s+)?\d+ (passed|failed|passing|failing)\b.*)$`)
)

// ErrorLine returns the line of the output of a failed command that says why, as far as a line can
// tell: one of a known class, or else the last one that starts with an error, or with the words of
// one, or the last one. It is "" when there is none.
func ErrorLine(output string) string {
	if _, line := errorLine(output); line != "" {
		return line
	}
	telling := slices.DeleteFunc(outputEnds(output), func(line string) bool {
		line = strings.TrimSpace(line)
		return line == "" || saysOnly.MatchString(line)
	})
	for _, says := range []*regexp.Regexp{namesError, saysWhy} {
		for _, line := range slices.Backward(telling) {
			if line = strings.TrimSpace(line); says.MatchString(line) {
				return line
			}
		}
	}
	if len(telling) == 0 {
		return ""
	}
	return strings.TrimSpace(telling[len(telling)-1])
}

// outputEnds returns the first and the last lines.
func outputEnds(output string) []string {
	lines := strings.Split(strings.TrimSpace(colors.ReplaceAllString(output, "")), "\n")
	if len(lines) > 2*classLines {
		lines = append(lines[:classLines:classLines], lines[len(lines)-classLines:]...)
	}
	return lines
}

func errorLine(output string) (class ErrorClass, line string) {
	lines := outputEnds(output)
	for _, known := range classes {
		for _, line := range lines {
			if line = strings.TrimSpace(line); known.text.MatchString(line) {
				return known.class, line
			}
		}
	}
	return "", ""
}
