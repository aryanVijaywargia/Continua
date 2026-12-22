package shell

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

var (
	quietPrograms = []string{
		"basename", "chmod", "cp", "date", "df", "dirname", "du", "echo", "git", "gofmt", "kill", "ln", "ls",
		"mkdir", "mv", "pip", "pkill", "printf", "ps", "pwd", "readlink", "realpath", "rm", "stat", "touch",
		"tree", "uname", "wc", "which", "whoami",
	}
	quietSubcommands = []string{"clean", "ci", "download", "fetch", "generate", "i", "install", "mod", "sync", "tidy"}
)

// isQuiet is true for a command that prints nothing that can be taken for the output of a
// check, and for a check itself.
func (c *Command) isQuiet() bool {
	if c.Program == "git" {
		return !slices.Contains([]string{"diff", "grep", "log", "show"}, c.Subcommand) ||
			slices.Contains(c.Args, "--stat") || slices.Contains(c.Args, "--oneline")
	}
	script := c.script()
	return c.prepares() || slices.Contains(quietPrograms, c.Program) || directTool(c) != nil ||
		slices.Contains(quietSubcommands, c.Subcommand) ||
		script != "" && (checkScript.MatchString(script) || quietScript.MatchString(script)) ||
		c.editsFiles() || c.showsSource() || c.onlySays()
}

// writesFile is true when the output goes to a file and not to the agent.
func (c *Command) writesFile() bool {
	return c.writesTo != "" && !slices.Contains([]string{"/dev/stdout", "/dev/stderr", "/dev/tty"}, c.writesTo)
}

// editsFiles is true for an editor that changes files in their place, and prints nothing.
func (c *Command) editsFiles() bool {
	switch c.Program {
	case "sed":
		return !c.readsOnly()
	case "perl":
		return slices.ContainsFunc(c.Args[:optionsEnd(c.Args, []string{"-e"})], perlInPlace.MatchString)
	case "find":
		// It prints names. What `-exec` runs can print anything.
		return !slices.ContainsFunc(c.Args, func(arg string) bool {
			return strings.HasPrefix(arg, "-exec") || strings.HasPrefix(arg, "-ok")
		})
	}
	return false
}

var (
	perlInPlace = regexp.MustCompile(`^-[0-9lnpsw]*i`)
	// Files of a repository that are not the output of a program.
	sourceFile = regexp.MustCompile(`(?i)\.(go|mod|py|pyi|js|jsx|mjs|cjs|ts|tsx|vue|svelte|css|scss|html|sql|rs|rb|java|kt|swift|c|cc|cpp|h|hpp|cs|php|sh|bash|zsh|toml|ya?ml|proto|graphql|tf)$`)
	outputFile = regexp.MustCompile(`(?i)\.(log|out|txt|json|jsonl|md|xml|tmp|err)\b|\blogs?\b|output|result|^/tmp/|^/var/`)
	// grep with a line number or a name before each line, or with no lines at all.
	numbered = regexp.MustCompile(`^(-[a-zA-Z]*[nclqL][a-zA-Z]*|--(line-number|count|files-with-matches|quiet))$`)
	valueArg = regexp.MustCompile(`^(-[a-zA-Z]*[ABCmeftgT]|--(include|exclude|exclude-dir|type|glob|regexp))$`)
)

// showsSource is true for a command that shows lines of source files. They can have the text
// of a check in them, but almost never at the start of a line.
func (c *Command) showsSource() bool {
	files := c.operands()
	switch c.Program {
	case "sed", "awk":
		files = files[min(1, len(files)):]
	case "cat", "head", "nl", "tail":
	case "grep", "egrep", "fgrep", "rg":
		// The pattern is one of these, and it can look like the name of a log too.
		return slices.ContainsFunc(c.Args, numbered.MatchString) &&
			!slices.ContainsFunc(files[min(1, len(files)):], outputFile.MatchString)
	default:
		return false
	}
	return len(files) > 0 && !slices.ContainsFunc(files, func(file string) bool {
		return !sourceFile.MatchString(file) || strings.HasPrefix(file, "/tmp/")
	})
}

// operands returns the words that are no options and no numbers of one.
func (c *Command) operands() []string {
	var words []string
	for i, arg := range c.Args {
		isValue := i > 0 && (valueArg.MatchString(c.Args[i-1]) || strings.HasPrefix(c.Args[i-1], "-") && isNumber(arg))
		if !strings.HasPrefix(arg, "-") && !isValue {
			words = append(words, arg)
		}
	}
	return words
}

var (
	// What a script can print or run besides its own print calls.
	opaqueCall = regexp.MustCompile(`\bprint\s+[^\s(]|subprocess|system|popen|exec|spawn|stdout|stderr|pprint|traceback|logging|__import__|` +
		`(?i:\.(log|out|txt|jsonl|md|xml)["'\x60])`)
	printCall = regexp.MustCompile(`\bprint\s*\(\s*|\bconsole\.\w+\s*\(\s*`)
	// The start of a message: a text that names something, or a number.
	message = regexp.MustCompile("^(\\)|[rbfu]?[\"'`]+[^{$%\"'`\\\\]|\\d|len\\(|sum\\(|json\\.dumps\\(|JSON\\.stringify\\()")
)

// onlySays is true for a script in the line itself, such as `python3 -c`, whose print calls
// start with a text of their own. A script that prints the content of a file does not.
func (c *Command) onlySays() bool {
	if c.inline == "" || opaqueCall.MatchString(c.inline) {
		return false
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
	if program = path.Base(program); program != "node" && !strings.HasPrefix(program, "python") {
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
