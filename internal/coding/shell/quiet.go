package shell

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

var (
	quietPrograms = []string{
		"basename", "chmod", "cp", "date", "df", "dirname", "du", "echo", "find", "git", "gofmt", "kill", "ln",
		"ls", "mkdir", "mv", "patch", "pip", "pkill", "printf", "ps", "pwd", "read", "readlink", "realpath", "rm", "stat", "touch",
		"tree", "uname", "wc", "which", "whoami",
	}
	quietSubcommands = []string{"clean", "ci", "download", "fetch", "generate", "i", "install", "mod", "sync", "tidy"}
	// filters print lines of what they read from a pipe. Those with false can read files instead.
	filters = map[string]bool{
		"awk": false, "cat": false, "column": false, "cut": false, "egrep": false, "fgrep": false, "grep": false, "head": false,
		"jq": false, "less": false, "nl": false, "perl": false, "rg": false, "sed": false, "sort": false, "tac": false, "tail": false, "tee": true,
		"tr": true, "uniq": false, "wc": true,
	}
)

// isQuiet is true for a command that prints nothing that can be taken for the output of a
// check, and for a check itself. A filter is as quiet as what it reads.
func (c *Command) isQuiet() bool {
	switch c.Program {
	case "git":
		return !slices.Contains([]string{"diff", "grep", "log", "show"}, c.Subcommand) ||
			slices.Contains(c.Args, "--stat") || slices.Contains(c.Args, "--oneline")
	case "find":
		// It prints names. What `-exec` runs can print anything.
		return !slices.ContainsFunc(c.Args, func(arg string) bool {
			return strings.HasPrefix(arg, "-exec") || strings.HasPrefix(arg, "-ok")
		})
	case "xargs":
		runs := c.runs()
		return runs != nil && directTool(runs) == nil && runs.isQuiet()
	}
	if c.readsPipe && c.isFilter() {
		return true
	}
	script := c.script()
	return c.prepares() || slices.Contains(quietPrograms, c.Program) || directTool(c) != nil ||
		slices.Contains(quietSubcommands, c.Subcommand) ||
		script != "" && (checkScript.MatchString(script) || quietScript.MatchString(script)) ||
		c.editsFiles() || c.showsSource() || c.onlySays()
}

// isFilter is true for a command that prints lines of what it reads from a pipe, and nothing
// else.
func (c *Command) isFilter() bool {
	always, known := filters[c.Program]
	return known && (always || len(c.files()) == 0) && (c.Program != "perl" || slices.ContainsFunc(c.Args, perlFilter.MatchString))
}

// runs returns the command that xargs runs.
func (c *Command) runs() *Command {
	words := unwrap(c.Args[optionsEnd(c.Args, []string{"-I", "-L", "-n", "-P", "-d"}):])
	if c.Program != "xargs" || len(words) == 0 {
		return nil
	}
	program := path.Base(words[0])
	return &Command{Program: program, Subcommand: subcommandOf(program, words[1:]), Args: words[1:]}
}

// writesElsewhere is true when the agent does not see the output of the command, and the
// file that gets it is not the one with the output of the check.
func (c *Command) writesElsewhere(check *Command) bool {
	if !isFile(c.writesTo) {
		return false
	}
	// Errors of a program that only reads are short messages about its files.
	if _, reads := readers[c.Program]; !reads && !c.hidesErrors {
		return false
	}
	if check.writesTo == "" {
		return true
	}
	sameName := path.Base(c.writesTo) == path.Base(check.writesTo)
	return !sameName && !strings.Contains(c.writesTo+check.writesTo, "$")
}

// isFile is false when there is no redirect, and for one that still leads to the agent.
func isFile(target string) bool {
	return target != "" && !strings.HasPrefix(target, ">(") &&
		!slices.Contains([]string{"/dev/stdout", "/dev/stderr", "/dev/tty", "/dev/fd/1", "/dev/fd/2"}, target)
}

var (
	// perlInPlace is the option of perl that writes the result back into the file.
	perlInPlace = regexp.MustCompile(`^-[0-9lnpsw]*i`)
	// perlFilter is the option that runs the script for each line of the input.
	perlFilter = regexp.MustCompile(`^-[0-9lsw]*[np]`)
)

// editsFiles is true for an editor that changes files in their place, and prints nothing.
func (c *Command) editsFiles() bool {
	switch c.Program {
	case "sed":
		return slices.ContainsFunc(c.Args, func(arg string) bool {
			return slices.ContainsFunc(readers["sed"], func(option string) bool { return strings.HasPrefix(arg, option) })
		})
	case "perl":
		return slices.ContainsFunc(c.Args[:optionsEnd(c.Args, []string{"-e"})], perlInPlace.MatchString)
	}
	return false
}

var (
	// Code, which is not the output of a program. A test or a sample can have that inside.
	sourceFile = regexp.MustCompile(`(?i)\.(go|mod|py|pyi|js|jsx|mjs|cjs|ts|tsx|vue|svelte|css|scss|rs|rb|java|kt|swift|c|cc|cpp|h|hpp|cs|php|proto|graphql|tf)$`)
	notSource  = regexp.MustCompile(`(?i)test|spec|fixture|sample|example|mock|snap|demo|output|result|report|\blogs?\b|\.(log|out|txt|jsonl?|md|xml|html|tmp|err)\b|^/tmp/|^/var/`)
	// grep with the number of the line before each line, or with no lines at all.
	numbered = regexp.MustCompile(`^(-[abhHiIEFGoPrRsSuUvwxz]*[nclqL][a-zA-Z]*|--(line-number|count|files-with-matches|quiet))$`)
	// The options that take the next word as their value, by program.
	valueOptions = map[string]*regexp.Regexp{
		"awk": regexp.MustCompile(`^-[Ffv]$`), "sed": regexp.MustCompile(`^(-[a-zA-Z]*[ef]|--expression|--file)$`),
		"perl": regexp.MustCompile(`^-[a-zA-Z0-9]*e$`),
		"cut":  regexp.MustCompile(`^(-[bcdf]|--(bytes|characters|delimiter|fields))$`), "sort": regexp.MustCompile(`^(-[kStT]|--(key|field-separator))$`),
		"uniq": regexp.MustCompile(`^-[fsw]$`), "jq": regexp.MustCompile(`^--(indent|tab)$`), "column": regexp.MustCompile(`^-[csoN]$`),
		"head": regexp.MustCompile(`^-[nc]$`), "tail": regexp.MustCompile(`^-[nc]$`),
		"grep": regexp.MustCompile(`^(-[a-zA-Z]*[ABCmefgtT]|--(include|exclude|exclude-dir|type|glob|regexp|file))$`),
	}
	// The options that say what to look for or to do. Without one, the first word says it.
	scriptOption = regexp.MustCompile(`^(-[a-zA-Z]*[ef]|--(expression|file|regexp)(=.*)?)$`)
)

// files returns the words that can be files of a program that reads some.
func (c *Command) files() []string {
	program := c.Program
	if slices.Contains([]string{"egrep", "fgrep", "rg"}, program) {
		program = "grep"
	}
	takesScript := slices.Contains([]string{"awk", "grep", "jq", "sed"}, program)
	var words []string
	for i, arg := range c.Args {
		if takesScript && program != "jq" && scriptOption.MatchString(arg) {
			takesScript = false
		}
		if strings.HasPrefix(arg, "-") || arg == "/dev/stdin" || program == "tail" && strings.HasPrefix(arg, "+") {
			continue
		}
		if options := valueOptions[program]; options == nil || i == 0 || !options.MatchString(c.Args[i-1]) {
			words = append(words, arg)
		}
	}
	if takesScript {
		words = words[min(1, len(words)):]
	}
	if c.readsFrom != "" {
		words = append(words, c.readsFrom)
	}
	return words
}

// showsSource is true for a command that shows lines of code. Those of grep start with their
// number, so none of them looks like the line of a check.
func (c *Command) showsSource() bool {
	files := c.files()
	switch c.Program {
	case "awk", "cat", "head", "nl", "sed", "tail":
		return len(files) > 0 && !slices.ContainsFunc(files, func(file string) bool {
			return !sourceFile.MatchString(file) || notSource.MatchString(file)
		})
	}
	return c.numbersLines()
}

// numbersLines is true for `grep -n`, also when xargs runs it.
func (c *Command) numbersLines() bool {
	if runs := c.runs(); runs != nil {
		c = runs
	}
	return slices.Contains([]string{"grep", "egrep", "fgrep", "rg"}, c.Program) && slices.ContainsFunc(c.Args, numbered.MatchString)
}

var (
	// What a script can print or run besides its own print calls.
	opaqueCall = regexp.MustCompile(`\bprint\b\s*[^\s(]|\bconsole\b(\.\w+)?\s*[^\s(.\w]|subprocess|system|popen|exec|eval|spawn|stdout|stderr|/dev/|` +
		`os\.write|traceback|__import__|\bhelp\(|SystemExit|\bexit\(\s*[^\s\d)]`)
	printCall = regexp.MustCompile(`\bprint\s*\(|\bconsole\.\w+\s*\(`)
	// The rest of a print call that has only fixed texts and numbers.
	message = regexp.MustCompile(`^\s*(` + printed + `(\s*,\s*` + printed + `)*)?\s*,?\s*\)`)
	imports = regexp.MustCompile(`(?:^|[\n;])\s*(?:import\s+([^\n;]+)|from\s+(\S+)\s+import)|\brequire\(\s*([^)]*)\)|\bimport\s*\(\s*([^)]*)\)`)
)

const printed = `("(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'|` + "`[^`$\\\\]*`" + `|\d+|len\([^()]*\)|\w+\.count\([^()]*\)|\w+\.length)`

// quietModules only run code of their own.
var quietModules = []string{
	"ast", "collections", "copy", "csv", "datetime", "fs", "fs/promises", "functools", "glob", "hashlib", "io",
	"itertools", "json", "math", "os", "os.path", "path", "pathlib", "random", "re", "shutil", "string", "sys",
	"textwrap", "time", "tomllib", "typing", "util", "uuid", "yaml",
}

// onlySays is true for a script in the line itself, such as `python3 -c`, that prints only
// fixed texts and numbers. One that prints a variable can print the content of a file.
func (c *Command) onlySays() bool {
	if c.inline == "" || opaqueCall.MatchString(c.inline) {
		return false
	}
	for _, found := range imports.FindAllStringSubmatch(c.inline, -1) {
		for _, name := range strings.Split(found[1]+found[2]+found[3]+found[4], ",") {
			if name, _, isNode := strings.Cut(name, " from "); isNode && name != "" {
				return false
			}
			name, _, _ = strings.Cut(strings.TrimSpace(name), " as ")
			if name = strings.TrimPrefix(strings.Trim(strings.TrimSpace(name), "\"'`"), "node:"); !slices.Contains(quietModules, name) {
				return false
			}
		}
	}
	for _, at := range printCall.FindAllStringIndex(c.inline, -1) {
		if !message.MatchString(c.inline[at[1]:]) {
			return false
		}
	}
	return true
}

// inlineScript returns the script that an interpreter gets from the line itself. input is the
// here-document of the command.
func inlineScript(program string, args []string, input string) string {
	if program != "node" && !strings.HasPrefix(program, "python") {
		return ""
	}
	for i, arg := range args {
		switch {
		case (arg == "-c" || arg == "-e") && i+1 < len(args):
			return args[i+1]
		case arg == "-":
			return input
		case !strings.HasPrefix(arg, "-"):
			return ""
		}
	}
	return input
}

// temporary is where a line writes what it reads again soon.
var temporary = regexp.MustCompile(`^["']?(/dev/|(/private)?/tmp/|(/private)?/var/folders/|\$\{?TMPDIR\b|\$\(mktemp)`)

// EditsFiles reports whether the line changes a file in place or writes a text into one, as far as the line says it. A
// temporary file does not count.
func (l *Line) EditsFiles() bool {
	return slices.ContainsFunc(l.Commands, func(c Command) bool {
		return c.editsFiles() || slices.Contains([]string{"cat", "echo", "printf"}, c.Program) && isFile(c.writesTo) && !temporary.MatchString(c.writesTo)
	})
}
