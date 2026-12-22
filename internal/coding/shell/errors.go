package shell

import (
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
	{NotFound, regexp.MustCompile(`(?i)command not found|^\S*sh: (\d+: |line \d+: )?\S+: not found$|missing script:|ERR_PNPM_NO_SCRIPT|no rule to make target|unknown command\b|no such command|This is not the tsc command you are looking for|could not determine executable to run|is not a \w+ command|command "[^"]+" not found|no module named`)},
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

// ErrorLine returns the line of an output that says why the command failed, or "".
func ErrorLine(output string) string {
	_, line := errorLine(output)
	return line
}

func errorLine(output string) (class ErrorClass, line string) {
	lines := strings.Split(strings.TrimSpace(colors.ReplaceAllString(output, "")), "\n")
	if len(lines) > 2*classLines {
		lines = append(lines[:classLines:classLines], lines[len(lines)-classLines:]...)
	}
	for _, known := range classes {
		for _, line := range lines {
			if line = strings.TrimSpace(line); known.text.MatchString(line) {
				return known.class, line
			}
		}
	}
	return "", ""
}
