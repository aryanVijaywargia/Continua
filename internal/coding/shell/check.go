package shell

import (
	"regexp"
	"slices"
	"strings"
)

// CheckVersion changes when Check, ErrorClass or MainFailed can give another answer for the same command. Counts of
// two versions cannot be compared.
const CheckVersion = 11

// Verdict is what the output of a check shows.
type Verdict string

// The verdicts, as in the contract.
const (
	Passed  Verdict = "passed"
	Failed  Verdict = "failed"
	Unknown Verdict = "unknown"
)

// Result is how a command that ran and ended did. A call that was denied, blocked or
// interrupted has no Result.
type Result struct {
	// Output is the whole output, before anything is cut.
	Output string
	// Marked is true when the history marks the command as failed.
	Marked bool
	// ExitCode is nil when the history does not have it.
	ExitCode *int
	// Cut is true when a part of the output is missing. A failure can be in that part.
	Cut bool
}

// Check is a test, build, lint or type check.
type Check struct {
	// Tool is a name from the list of this package, so it is never private.
	Tool    string
	Verdict Verdict
	// FeedsPipe is true when the check writes into a pipe and the shell returned the result
	// of the next command.
	FeedsPipe bool
	// Evidence is the line of the output that shows the failure. It is private text.
	Evidence string
	// ByMain is true when the main command of the line is the check.
	ByMain bool
	// RanNothing is true for a test run that ran no test, and then the Verdict is not Passed.
	RanNothing bool
}

// tool is a check that this package knows.
type tool struct {
	name string
	// runs reports whether a command is this check.
	runs func(*Command) bool
	// failed has text that only a failed run prints, the most telling first.
	failed []*regexp.Regexp
	// weak has text that a failed run prints at its end, and that other programs print too. It
	// counts when no good text, of a run that went well, comes after it.
	weak, good *regexp.Regexp
	// passed has text that only a run without a failure prints. A tool that says nothing then
	// has none.
	passed *regexp.Regexp
	// nothing has the lines that a run without a test prints. Only a test runner has it.
	nothing *regexp.Regexp
	// inParts is true for a runner that says for each package how it went, and not for all.
	inParts bool
	// compiles is true for a tool whose errors look like those of a linter, only without the
	// name of one.
	compiles bool
}

func program(names ...string) func(*Command) bool {
	return func(c *Command) bool { return slices.Contains(names, c.Program) }
}

func subcommand(name string, subcommands ...string) func(*Command) bool {
	return func(c *Command) bool { return c.Program == name && slices.Contains(subcommands, c.Subcommand) }
}

func lines(patterns ...string) []*regexp.Regexp {
	compiled := make([]*regexp.Regexp, len(patterns))
	for i, pattern := range patterns {
		compiled[i] = regexp.MustCompile(`(?m)` + pattern)
	}
	return compiled
}

func line(pattern string) *regexp.Regexp { return regexp.MustCompile(`(?m)` + pattern) }

// goError needs the column, because a line of Go's log package has only the file and the line.
const goError = `^\S*\.go:\d+:\d+: .+`

// lintMessage ends with the name of its linter. One of Go can end in `(T)`, after no space.
const lintMessage = `^\S+\.go:\d+:\d+: .+ \(([a-z]\w*|[A-Z]+\d+)\)$`

// Programs also print lines that start with `error: `, so these need what only rustc and cargo
// add to it.
const (
	rustError  = `^error(\[E\d+\]: .*|: .*\n\s+--> .*)`
	cargoError = `^error: (could not compile|test failed|test run failed|\d+ targets? failed).*`
)

var tools = []tool{
	{
		name:    "go test",
		runs:    subcommand("go", "test"),
		failed:  lines(`^--- FAIL: .+`, `^FAIL\t.+`, `^\{.*"Action":"fail".*`),
		weak:    line(`^FAIL$`),
		good:    line(`^ok  \t.+|^PASS$|^--- PASS: `),
		passed:  line(`^ok  \t.+|^PASS$`),
		nothing: line(`^\?\s+\S+\s+\[no test files\]$|^ok  \t.*\[no tests to run\]$|^testing: warning: no tests to run$(\nPASS$)?`), inParts: true,
	},
	{name: "go vet", runs: subcommand("go", "vet"), failed: lines(`^(vet: )?` + goError[1:]), compiles: true},
	{name: "go build", runs: subcommand("go", "build", "install"), failed: lines(goError), compiles: true},
	{
		name:   "golangci-lint",
		runs:   program("golangci-lint"),
		failed: lines(lintMessage, `^[1-9]\d* issues:$`),
		passed: line(`^0 issues\.$`),
	},
	{
		name: "pytest",
		runs: program("pytest", "py.test"),
		failed: lines(`^(FAILED|ERROR) \S+\.py(::.*| - .*)?$`, `^=+ (FAILURES|ERRORS) =+$`,
			`^(=+ )?([1-9]\d* \w+, )*[1-9]\d* (failed|errors?)\b.* in [\d.]+s.*`,
			`^(FAIL Required test coverage|ERROR: Coverage failure).*`),
		passed:  line(`^(=+ )?(\d+ \w+, )*[1-9]\d* passed\b.* in [\d.]+s`),
		nothing: line(`^(=+ )?(no tests ran|\d+ (skipped|deselected|warnings?)(, \d+ (skipped|deselected|warnings?))*) in [\d.]+s`),
	},
	{
		name:    "unittest",
		runs:    program("unittest"),
		failed:  lines(`^(FAIL|ERROR): \w+ \(.+`, `^FAILED \(.+\)$`),
		passed:  line(`^OK( \(.+\))?$`),
		nothing: line(`^Ran 0 tests in .*\s+(OK( \(.+\))?|NO TESTS RAN)$`),
	},
	{
		name: "vitest",
		runs: program("vitest"),
		failed: lines(`^\s*FAIL  \S.*`, `^\s*Test Files\s+[1-9]\d* failed.*`, `^\s*Tests\s+[1-9]\d* failed.*`,
			`^Vitest caught \d+ unhandled errors?.*`, `^\s*Errors\s+[1-9]\d* errors?$`, `^ERROR: Coverage for .*`),
		passed:  line(`^\s*Test Files\s+[1-9]\d* passed`),
		nothing: line(`^\s*No test files found\b.*|^\s*Tests\s+(no tests|\d+ (skipped|todo)( \| \d+ (skipped|todo))*( \(\d+\))?)$`),
	},
	{
		name: "jest",
		runs: program("jest"),
		failed: lines(`^\s*FAIL \S.*`, `^Test Suites: .*\b[1-9]\d* failed.*`, `^Tests: .*\b[1-9]\d* failed.*`,
			`^Jest: .* threshold .* not met.*`),
		// `Tests:` does not count a file that could not load.
		passed:  line(`^Test Suites: .*\b[1-9]\d* passed`),
		nothing: line(`^No tests found\b.*|^Tests: +\d+ (skipped|todo)(, \d+ (skipped|todo))*, \d+ total$`),
	},
	{
		name:   "playwright",
		runs:   subcommand("playwright", "test"),
		failed: lines(`^\s+[1-9]\d* failed$`),
		// The failures are in the lines before it.
		passed:  line(`^.*\n\s+[1-9]\d* passed \(`),
		nothing: line(`^Error: No tests found\b.*|^\s+\d+ skipped$`),
	},
	{
		name:    "mocha",
		runs:    program("mocha"),
		failed:  lines(`^\s+[1-9]\d* failing$`),
		passed:  line(`^\s+[1-9]\d* passing \(`),
		nothing: line(`^\s+0 passing \(.*`),
	},
	{
		name: "tsc",
		runs: program("tsc", "vue-tsc"),
		failed: lines(`^\S.*\(\d+,\d+\): error TS\d+: .*`, `^\S+:\d+:\d+ - error TS\d+: .*`,
			`^error TS\d+: .*`, `^Found [1-9]\d* errors?\b.*`),
		passed: line(`^Found 0 errors\b`),
	},
	{
		name:   "eslint",
		runs:   program("eslint"),
		failed: lines(`^✖ \d+ problems? \([1-9]\d* errors?,.*`, `^ESLint found too many warnings.*`),
	},
	{
		name:   "prettier",
		runs:   program("prettier"),
		failed: lines(`^\[warn\] Code style issues found.*`, `^\[error\] \S+: \w*Error: .+`),
		passed: line(`^All matched files use Prettier code style!$`),
	},
	{
		name:   "ruff",
		runs:   subcommand("ruff", "check"),
		failed: lines(`^Found \d+ errors? \(\d+ fixed, [1-9]\d* remaining\)\.$`, `^Found [1-9]\d* errors?\.$`),
		passed: line(`^All checks passed!$`),
	},
	{
		name:   "mypy",
		runs:   program("mypy"),
		failed: lines(`^\S+\.pyi?:\d+(:\d+)?: error: .*`, `^Found [1-9]\d* errors? in .*`),
		passed: line(`^Success: no issues found`),
	},
	{
		name:   "pyright",
		runs:   program("pyright", "basedpyright"),
		failed: lines(`^[1-9]\d* errors?, .*`),
		passed: line(`^0 errors, `),
	},
	{
		name:    "cargo test",
		runs:    subcommand("cargo", "test", "nextest"),
		failed:  lines(`^test \S+ \.\.\. FAILED$`, `^test result: FAILED\..*`, rustError, cargoError),
		passed:  line(`^test result: ok\.`),
		nothing: line(`^test result: ok\. 0 passed; 0 failed;.*$`), inParts: true,
	},
	{
		name:   "cargo",
		runs:   subcommand("cargo", "build", "check", "clippy"),
		failed: lines(rustError, cargoError),
		passed: line(`^\s+Finished `),
	},
	{
		name:   "gradle",
		runs:   program("gradle", "gradlew"),
		failed: lines(`^> Task \S+ FAILED$`, `^BUILD FAILED\b.*`),
		passed: line(`^BUILD SUCCESSFUL\b`),
	},
	{
		name:   "maven",
		runs:   program("mvn", "mvnw"),
		failed: lines(`^\[ERROR\] Failed to execute goal .+`, `^\[INFO\] BUILD FAILURE$`),
		passed: line(`^\[INFO\] BUILD SUCCESS$`),
	},
	{
		name:   "xcodebuild",
		runs:   program("xcodebuild"),
		failed: lines(`^\S+:\d+:\d+: error: .*`, `^\*\* \w+( \w+)* FAILED \*\*$`),
		passed: line(`^\*\* \w+( \w+)* SUCCEEDED \*\*$`),
	},
	{
		name:    "rspec",
		runs:    program("rspec"),
		failed:  lines(`^rspec \S+:\d+ # .*`, `^\d+ examples?, [1-9]\d* failures?.*`),
		passed:  line(`^[1-9]\d* examples?, 0 failures`),
		nothing: line(`^0 examples, 0 failures.*`),
	},
	{
		name:   "vite build",
		runs:   subcommand("vite", "build"),
		failed: lines(`^error during build:.*`),
		passed: line(`^✓ built in `),
	},
	// These know that a script failed, and not which check it ran.
	{name: "make", runs: subcommand("make"), failed: lines(`^make(\[\d+\])?: \*\*\* .* Error \d+$`)},
	{
		name: "package script",
		runs: subcommand("npm"),
		failed: lines(`^npm (error|ERR!) Lifecycle script .*`, `^\s*ELIFECYCLE\b.*`, `^error: script ".+" exited with code [1-9].*`,
			`^error Command failed with exit code [1-9]\d*\.$`),
	},
}

var (
	// A target or script with such a name runs a check, and its output says which one.
	checkScript = regexp.MustCompile(`(?i)test|lint|check|build|types?\b|vet|verify|\bci\b|e2e`)
	// Tools that run one script in several packages put the name before each line.
	scriptPrefix = regexp.MustCompile(`(?m)^[\w@/.-]+[: ][\w:-]*(test|lint|check|build|types?|vet|e2e)[\w:-]*[:$] ?`)
	// Such a script prints nothing that looks like the result of a check.
	quietScript = regexp.MustCompile(`(?i)gen|format|fmt|install|clean|sync`)
	colors      = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")
	// What agents put in the place of a part of a long output.
	cutOutput = regexp.MustCompile(`(?mi)^<persisted-output>|^Output too large \(|\[\d+ (lines|characters|chars|bytes|tokens) truncated\]|\[output truncated`)
	bareFail  = line(`^FAIL$`)
	// saysFailure is a text that a line can print itself, and that a failed check could print.
	saysFailure = regexp.MustCompile(`(?i)fail|err|not ok|✗|✖|×`)
)

// Check finds the check that the line ran and what its output shows. It is nil when the line
// ran no check that this package knows. A line with several checks gives the last one that
// failed, or else the last one: after `&&`, the ones before it have passed.
func (l *Line) Check(result Result) *Check {
	output := strings.ReplaceAll(colors.ReplaceAllString(result.Output, ""), "\r\n", "\n")
	linted := linterOutput.MatchString(output) || slices.ContainsFunc(l.Commands, func(c Command) bool { return c.lints() })
	cut := result.Cut || cutOutput.MatchString(output)
	main := l.Main()
	var last, failed *Check
	var failedBy *Command
	for i := range l.Commands {
		command := &l.Commands[i]
		known, text := toolOf(command, l.withoutNumbered(command, output), linted)
		if known == nil {
			continue
		}
		last = &Check{Tool: known.name, Verdict: Unknown, FeedsPipe: command.feedsPipe, ByMain: command == main}
		if l.hidesOutput(command) {
			continue
		}
		if evidence := known.failure(l.withoutSaid(i, text, false), linted); evidence != "" {
			last.Verdict, last.Evidence = Failed, evidence
			// The output does not say which of two runs of one tool failed.
			if failed != nil && failed.Tool == last.Tool {
				last.FeedsPipe = last.FeedsPipe && failed.FeedsPipe
			}
			failed, failedBy = last, command
			continue
		}
		text = l.withoutSaid(i, text, true)
		// A package with tests can be in a part of the output that is not here.
		if rest, ok := known.ranNothing(text); ok && (!known.inParts || l.showsAll(command)) {
			last.RanNothing = !cut && !known.passes(rest) && l.showsEnd(command) && l.testsAlone(command)
			text = rest
		}
		if known.passes(text) && !last.RanNothing && known.failure(text, linted) == "" && !cut &&
			l.showsEnd(command) && !l.canHideFailure(command, text) && (!result.Marked || !l.decidesAlone(command)) {
			last.Verdict = Passed
		}
	}
	if failed != nil {
		if !result.Marked && failedBy.hasToFail {
			failed.Verdict, failed.Evidence = Unknown, ""
		}
		return failed
	}
	if last != nil && l.failedAlone(result) {
		last.Verdict = Failed
	}
	return last
}

// toolOf returns the check that a command is, and the output without the prefixes of a script.
// The output says which check a script of the repository runs, such as `make test`.
func toolOf(command *Command, output string, linted bool) (known *tool, text string) {
	if known := directTool(command); known != nil {
		return known, output
	}
	if !checkScript.MatchString(command.script()) {
		return nil, ""
	}
	// Such a script can run a linter without saying so.
	linted = linted || !strings.Contains(command.script(), "build")
	texts := []string{output}
	if stripped := scriptPrefix.ReplaceAllString(output, ""); stripped != output {
		texts = append(texts, stripped)
	}
	for _, text := range texts {
		if i := slices.IndexFunc(tools, func(t tool) bool { return t.isNamed(text, linted) }); i >= 0 {
			return &tools[i], text
		}
	}
	for _, text := range texts {
		if i := slices.IndexFunc(tools, func(t tool) bool { return t.passed != nil && t.passed.MatchString(text) }); i >= 0 {
			return &tools[i], text
		}
	}
	return nil, ""
}

// passes reports whether the output has text of a run without a failure.
func (t *tool) passes(output string) bool { return t.passed != nil && t.passed.MatchString(output) }

// ranNothing returns the output without the lines that say that no test ran, and whether it had one.
func (t *tool) ranNothing(output string) (rest string, ok bool) {
	if t.nothing == nil || !t.nothing.MatchString(output) {
		return output, false
	}
	return t.nothing.ReplaceAllString(output, ""), true
}

// RunsTests reports whether a Check with this Tool is a test runner. Others, such as make, can run
// tests too, and then only the name of the target says so.
func RunsTests(name string) bool {
	return slices.ContainsFunc(tools, func(t tool) bool { return t.name == name && t.nothing != nil })
}

func directTool(command *Command) *tool {
	if i := slices.IndexFunc(tools, func(t tool) bool { return t.runs(command) }); i >= 0 {
		return &tools[i]
	}
	return nil
}

var (
	linter = line(lintMessage)
	// linterOutput is what golangci-lint prints, also around messages that name no linter.
	linterOutput = line(lintMessage + `|^[1-9]\d* issues:$`)
	// goPackage is the line that Go puts above the errors of a package.
	goPackage = regexp.MustCompile(`^# (command-line-arguments|\S*[./]\S*)( \[.+\])?$`)
)

// lints is true for a command that can print the messages of a linter.
func (c *Command) lints() bool {
	return slices.Contains([]string{"golangci-lint", "revive", "staticcheck"}, c.Program) ||
		c.script() != "" && strings.Contains(strings.ToLower(strings.Join(c.Args, " ")), "lint")
}

// failure returns the line that only a failed run prints, or "". linted says that the output
// can have messages of a linter too, and a filter can have cut their ends.
func (t *tool) failure(output string, linted bool) string {
	for _, pattern := range t.failed {
		for _, at := range pattern.FindAllStringIndex(output, -1) {
			found, _, _ := strings.Cut(strings.TrimSpace(output[at[0]:at[1]]), "\n")
			if found == "" || t.compiles && (linter.MatchString(found) || linted && !goPackage.MatchString(lastLine(output[:at[0]]))) {
				continue
			}
			return found
		}
	}
	if t.weak != nil {
		if at := t.weak.FindAllStringIndex(output, -1); len(at) > 0 && !t.good.MatchString(output[at[len(at)-1][1]:]) {
			return output[at[len(at)-1][0]:at[len(at)-1][1]]
		}
	}
	return ""
}

// isNamed reports whether the output is that of a failed run of this check. For that, weak text
// needs other text of the check next to it.
func (t *tool) isNamed(output string, linted bool) bool {
	return t.failure(output, linted) != "" && (t.weak == nil || (&tool{failed: t.failed}).failure(output, linted) != "" || t.good.MatchString(output))
}

func lastLine(text string) string {
	text = strings.TrimSuffix(text, "\n")
	return text[strings.LastIndexByte(text, '\n')+1:]
}

// withoutSaid removes the lines that the echos of the line print. all is false for the text
// that has to show a failure: there an echo that runs only after one can say so.
func (l *Line) withoutSaid(check int, output string, all bool) string {
	for i := range l.Commands {
		c := &l.Commands[i]
		if c.Program != "echo" && c.Program != "printf" || !all && l.followsFailure(c, check) {
			continue
		}
		said := strings.Join(c.Args[countWhile(c.Args, echoOption.MatchString):], " ")
		for text := range strings.Lines(strings.ReplaceAll(said, `\n`, "\n")) {
			if text = strings.TrimSpace(text); text == "" {
				continue
			}
			if all && c.repeats && saysFailure.MatchString(text) {
				continue // In a loop nothing says which of these lines are from the check.
			}
			places := regexp.MustCompile(`(?m)^[ \t]*`+regexp.QuoteMeta(text)+`[ \t]*$`).FindAllStringIndex(output, -1)
			if !c.repeats && len(places) > 1 { // The others are from a program.
				places = places[len(places)-1:]
			}
			for _, at := range slices.Backward(places) {
				output = output[:at[0]] + output[at[1]:]
			}
		}
	}
	return output
}

var (
	echoOption = regexp.MustCompile(`^-[neE]+$`)
	// exitCode is a word with the result of an earlier command.
	exitCode = regexp.MustCompile(`(?i)\$(\?|\{?(PIPESTATUS|e?rc|ret|code|status|exit\w*)\b)`)
)

// followsFailure is true for a command that runs only when the check failed, or when a test of
// an exit code says so.
func (l *Line) followsFailure(c *Command, check int) bool {
	for when := c.after; when != nil; when = when.before {
		if when.failed && when.first <= check && check < when.last ||
			slices.ContainsFunc(l.Commands[when.first:when.last], func(test Command) bool {
				return test.prepares() && slices.ContainsFunc(test.Args, exitCode.MatchString)
			}) {
			return true
		}
	}
	return false
}

// hidesOutput is true when the output can be from something else: the shell did not wait for
// the check, or another command of the line prints text that this package does not know.
func (l *Line) hidesOutput(check *Command) bool {
	return check.background || slices.ContainsFunc(l.Commands, func(c Command) bool {
		if c.pipeline == check.pipeline && c.readsPipe && c.isFilter() {
			return false
		}
		if c.writesElsewhere(check) || c.isQuiet() && !l.losesNumbers(&c) {
			return false
		}
		return !l.readsFileOf(&c, check)
	})
}

// canHideFailure is true when nobody shows the output of the check, or when the output has a
// failure that can be its own. A whole output of `go test` names each package that failed.
func (l *Line) canHideFailure(check *Command, output string) bool {
	if isFile(check.writesTo) && !slices.ContainsFunc(l.Commands, func(c Command) bool { return l.readsFileOf(&c, check) }) {
		return true
	}
	return bareFail.MatchString(output) && !l.showsAll(check)
}

// showsAll is true when nothing can be missing from the output of the check.
func (l *Line) showsAll(check *Command) bool {
	return directTool(check) != nil && !check.repeats && !slices.ContainsFunc(l.Commands, func(c Command) bool {
		return c.readsPipe || l.readsFileOf(&c, check)
	})
}

// testsAlone is true when nothing else in the line can have run tests.
func (l *Line) testsAlone(check *Command) bool {
	for i := range l.Commands {
		if c := &l.Commands[i]; c != check && c.canTest() == MayTest && !l.readsFileOf(c, check) {
			return false
		}
	}
	return !check.repeats && len(l.inner) == 0
}

var (
	// failureWord is a word of a failure in a pattern, and not a part of another word.
	failureWord = regexp.MustCompile(`(?i)(^|[^a-z])(fail\w*|errors?|panic|not ok)([^a-z]|$)|✗|✖|×`)
	inverted    = regexp.MustCompile(`^(-[a-zA-Z]*v[a-zA-Z]*|--invert-match)$`)
)

// LooksForFailures is true when a filter of the line searches what it reads for the words of a
// failure, as in `go test ./... | grep FAIL`.
func (l *Line) LooksForFailures() bool {
	return slices.ContainsFunc(l.Commands, func(c Command) bool {
		return c.readsPipe && slices.Contains([]string{"egrep", "fgrep", "grep", "rg"}, c.Program) &&
			slices.ContainsFunc(c.Args, failureWord.MatchString) && !slices.ContainsFunc(c.Args, inverted.MatchString)
	})
}

// Ran looks for a check by its name, that of Check.Tool. hides is true when the shell can return a good result although the
// check failed, as in `go test ./... | tail`, `go test ./...; date` and `go test ./... || true`.
func (l *Line) Ran(tool, output string) (ran, hides bool) {
	output = colors.ReplaceAllString(output, "")
	linted := linterOutput.MatchString(output) || slices.ContainsFunc(l.Commands, func(c Command) bool { return c.lints() })
	for i := range l.Commands {
		command := &l.Commands[i]
		if known, _ := toolOf(command, l.withoutNumbered(command, output), linted); known != nil && known.name == tool {
			ran, hides = true, hides || l.canHide(i)
		}
	}
	return ran, hides
}

// Hides is what Ran says of a line that is known to have run the check, without its output. In `npm test | tail` only the
// output has the name of the check.
func (l *Line) Hides(tool string) bool {
	if ran, hides := l.Ran(tool, ""); ran {
		return hides
	}
	for i := range l.Commands {
		if IsCheckScript(l.Commands[i].Program, l.Commands[i].Subcommand) && l.canHide(i) {
			return true
		}
	}
	return false
}

// canHide is true when the line can have a good result although this command failed.
func (l *Line) canHide(i int) bool {
	command := &l.Commands[i]
	return (!command.decides || command.repeats) && !command.hasToFail && !l.passesOn(i)
}

// passesOn is true when a later command gives the error of a check to the shell, as in `go test ./... | tail; exit
// ${PIPESTATUS[0]}`, `go test ./... || exit 1` and `go test ./... & wait $!`.
func (l *Line) passesOn(check int) bool {
	return slices.ContainsFunc(l.Commands[check+1:], func(c Command) bool {
		switch c.Program {
		case "exit", "return":
			return !slices.Equal(c.Args, []string{"0"})
		case "false":
			return c.decides
		case "test", "[", "wait":
			return c.decides && slices.ContainsFunc(c.Args, func(arg string) bool { return strings.Contains(arg, "$") })
		}
		return false
	})
}

// decidesAlone is true when no other command can be why the line failed.
func (l *Line) decidesAlone(check *Command) bool {
	for i := range l.Commands {
		if c := &l.Commands[i]; c != check && c.decides && !c.prepares() && !c.shortens() {
			return false
		}
	}
	return check.decides
}

// losesNumbers is true when a later command of the pipeline can cut the numbers of `grep -n`
// from its lines. Then they look like the lines of the file.
func (l *Line) losesNumbers(grep *Command) bool {
	return grep.numbersLines() && slices.ContainsFunc(l.Commands, func(c Command) bool {
		return c.pipeline == grep.pipeline && slices.Contains([]string{"awk", "cut", "jq", "perl", "sed", "tr"}, c.Program)
	})
}

// numberedLine is a line of `grep -n`, and not the place of an error with a line and a column.
var numberedLine = regexp.MustCompile(`(?m)^([^\s:]+:)?\d+[:-]([^\d\n].*)?$`)

// withoutNumbered removes the lines of another `grep -n`: they can be from an old log.
func (l *Line) withoutNumbered(check *Command, output string) string {
	if slices.ContainsFunc(l.Commands, func(c Command) bool { return c.pipeline != check.pipeline && c.numbersLines() }) {
		return numberedLine.ReplaceAllString(output, "")
	}
	return output
}

// readsFileOf is true for a command that shows the file with the output of the check, and no
// file but those of checks.
func (l *Line) readsFileOf(c, check *Command) bool {
	files := c.files()
	return check.writesTo != "" && slices.Contains(files, check.writesTo) && !slices.ContainsFunc(files, func(file string) bool {
		return !slices.ContainsFunc(l.Commands, func(writer Command) bool {
			return writer.writesTo == file && directTool(&writer) != nil
		}) && file != check.writesTo
	})
}

// showsEnd is true when the end of the output of the check, which says how it went, is there.
func (l *Line) showsEnd(check *Command) bool {
	return !slices.ContainsFunc(l.Commands, func(c Command) bool {
		reads := c.pipeline == check.pipeline && c.readsPipe || l.readsFileOf(&c, check)
		return reads && !slices.Contains([]string{"cat", "tail", "tee"}, c.Program)
	})
}

// failedAlone is true when the mark of the history can only come from a check: it is the only
// command that decides, and it ended by itself with an error.
func (l *Line) failedAlone(result Result) bool {
	if !result.Marked || result.class() != "" {
		return false
	}
	if code := result.ExitCode; code != nil && *code > 2 {
		return false
	}
	deciding := slices.DeleteFunc(slices.Clone(l.Commands), func(c Command) bool {
		isTest := c.Program == "[" || c.Program == "test"
		return !c.decides || c.prepares() && !isTest
	})
	return len(deciding) == 1 && directTool(&deciding[0]) != nil
}
