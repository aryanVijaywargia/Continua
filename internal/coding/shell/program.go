package shell

import (
	"path"
	"slices"
	"strings"
)

// wrappers run the program that follows them. The value has their options that take a value.
var wrappers = map[string][]string{
	"command": nil,
	"env":     {"-u", "--unset", "-C", "--chdir", "-S"},
	"exec":    {"-a"},
	"nice":    {"-n", "--adjustment"},
	"nohup":   nil,
	"sudo":    {"-u", "--user", "-g", "--group"},
	"time":    {"-f", "-o"},
	"timeout": {"-s", "--signal", "-k", "--kill-after"},
	"npx":     {"-p", "--package"},
	"bunx":    nil,
	"uvx":     {"--from", "--with", "--python", "-p"},
}

// runners run the program that follows one of these subcommands.
var runners = map[string][]string{
	"bun":    {"x"},
	"npm":    {"exec", "x"},
	"pipenv": {"run"},
	"pnpm":   {"exec", "dlx"},
	"poetry": {"run"},
	"uv":     {"run"},
	"yarn":   {"exec", "dlx"},
	"bundle": {"exec"},
}

// packagePrograms are the checks that `yarn` and `pnpm` also run without a subcommand.
var packagePrograms = []string{"eslint", "jest", "mocha", "playwright", "prettier", "tsc", "vite", "vitest", "vue-tsc"}

// valued has the options before a subcommand that take a value. A program that is not here
// has no subcommand.
var valued = map[string][]string{
	"apt":            nil,
	"apt-get":        nil,
	"brew":           nil,
	"bun":            {"--cwd", "--filter"},
	"bundle":         nil,
	"cargo":          {"--manifest-path", "--config", "-C"},
	"docker":         {"-H", "--host", "-c", "--context"},
	"docker-compose": {"-f", "--file", "-p", "--project-name", "--env-file", "--profile"},
	"dotnet":         nil,
	"gcloud":         {"--project"},
	"gh":             {"-R", "--repo"},
	"git":            {"-C", "-c", "--git-dir", "--work-tree"},
	"go":             {"-C"},
	"gradle":         {"-p"},
	"gradlew":        {"-p"},
	"just":           {"-f", "--justfile", "-d"},
	"kubectl":        {"-n", "--namespace", "--context"},
	"make":           {"-C", "-f", "-j", "--directory", "--file"},
	"mvn":            {"-f", "-pl", "-P"},
	"mvnw":           {"-f", "-pl", "-P"},
	"npm":            {"--prefix", "-w", "--workspace", "-C"},
	"pip":            nil,
	"pip3":           nil,
	"pipenv":         nil,
	"playwright":     nil,
	"pnpm":           {"--filter", "-F", "-C", "--dir"},
	"poetry":         {"-C", "--directory"},
	"ruff":           nil,
	"swift":          nil,
	"terraform":      nil,
	"turbo":          {"--filter", "-F"},
	"uv":             {"--directory", "--project", "--with", "--python", "-p", "--extra", "--group"},
	"vite":           nil,
	"yarn":           {"--cwd"},
}

// interpreters run a script, whose name says what the command does.
var interpreters = []string{"bash", "deno", "node", "php", "python", "python3", "ruby", "sh", "ts-node", "tsx", "zsh"}

var shells = []string{"bash", "dash", "sh", "zsh"}

// scriptRunners run a script or a target that the repository names.
var scriptRunners = []string{"bun", "just", "make", "npm", "pnpm", "turbo", "yarn"}

// unwrap returns the words from the program that does the work.
func unwrap(words []string) []string {
	for len(words) > 1 {
		program, args := path.Base(words[0]), words[1:]
		options, wraps := wrappers[program]
		switch {
		case wraps:
			args = args[optionsEnd(args, options):]
			if program == "env" || program == "sudo" {
				args = args[countWhile(args, isAssignment):]
			}
			if program == "timeout" && len(args) > 0 {
				args = args[1:]
			}
		case runners[program] != nil:
			args = args[optionsEnd(args, valued[program]):]
			if program == "yarn" && len(args) > 2 && args[0] == "workspace" {
				words = append([]string{program}, args[2:]...)
				continue
			}
			if len(args) > 0 && slices.Contains(packagePrograms, args[0]) {
				break
			}
			if len(args) == 0 || !slices.Contains(runners[program], args[0]) {
				return words
			}
			args = args[1:]
			args = args[optionsEnd(args, valued[program]):]
		default:
			return words
		}
		if len(args) == 0 {
			return words
		}
		words = append([]string{withoutVersion(args[0])}, args[1:]...)
	}
	return words
}

// programName is the name of a program without its folder. What only the shell can fill in stays as it
// is written: the slash in `$(dirname /a/b)` is not between a folder and a program.
func programName(word string) string {
	if strings.Contains(word, "$") && strings.LastIndexAny(word, ")}") > strings.LastIndex(word, "/") {
		return word
	}
	return path.Base(word)
}

// withoutVersion turns `vitest@latest` into `vitest`, and leaves the folder `toolchain@v1.2/bin`.
func withoutVersion(name string) string {
	if at := strings.LastIndex(name, "@"); at > strings.LastIndex(name, "/")+1 {
		return name[:at]
	}
	return name
}

// optionsEnd is the place of the first word that is no option and no value of one.
func optionsEnd(args, withValue []string) int {
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		if args[i] == "--" {
			return i + 1
		}
		if slices.Contains(withValue, args[i]) {
			// The number of `make -j` can be missing.
			if args[i] != "-j" || i+1 < len(args) && isNumber(args[i+1]) {
				i++
			}
		}
		i++
	}
	return min(i, len(args))
}

func countWhile(words []string, is func(string) bool) int {
	if i := slices.IndexFunc(words, func(word string) bool { return !is(word) }); i >= 0 {
		return i
	}
	return len(words)
}

func isNumber(word string) bool { return word != "" && strings.Trim(word, "0123456789") == "" }

func isAssignment(word string) bool {
	name, _, found := strings.Cut(word, "=")
	return found && name != "" && !strings.ContainsAny(name, "/-. ")
}

// shellScript returns the script of `bash -c`, and whether its options have pipefail.
func shellScript(program string, args []string) (script string, pipefail, ok bool) {
	if !slices.Contains(shells, program) {
		return "", false, false
	}
	for i := 0; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		if strings.HasPrefix(args[i], "--") {
			continue
		}
		if strings.HasSuffix(args[i], "o") && i+1 < len(args) {
			i++
			pipefail = pipefail || args[i] == "pipefail"
			continue
		}
		if strings.Contains(args[i], "c") && i+1 < len(args) {
			return args[i+1], pipefail, true
		}
	}
	return "", false, false
}

// pythonModule turns `python -m pytest` into `pytest`.
func pythonModule(program string, args []string) (name string, rest []string) {
	if !strings.HasPrefix(program, "python") {
		return program, args
	}
	if i := slices.Index(args[:optionsEnd(args, []string{"-W", "-X"})], "-m"); i >= 0 && i+1 < len(args) {
		return args[i+1], args[i+2:]
	}
	return program, args
}

func subcommandOf(program string, args []string) string {
	if slices.Contains(interpreters, program) {
		if i := optionsEnd(args, nil); i < len(args) && !slices.Contains(args[:i], "-c") && !slices.Contains(args[:i], "-e") {
			return path.Base(args[i])
		}
		return ""
	}
	options, known := valued[program]
	if !known {
		return ""
	}
	args = args[optionsEnd(args, options):]
	if program == "make" {
		args = args[countWhile(args, isAssignment):]
	}
	if len(args) == 0 {
		return ""
	}
	first, rest := args[0], args[1:]
	switch {
	case program == "docker" && first == "compose":
		rest = rest[optionsEnd(rest, valued["docker-compose"]):]
	case first == "run" && slices.Contains(scriptRunners, program), program == "gh":
		rest = rest[optionsEnd(rest, options):]
	default:
		return first
	}
	if len(rest) == 0 {
		return first
	}
	return first + " " + rest[0]
}

// script returns the name of the script or the target that a script runner runs.
func (c *Command) script() string {
	if !slices.Contains(scriptRunners, c.Program) {
		return ""
	}
	return strings.TrimPrefix(c.Subcommand, "run ")
}

// IsCheckScript reports whether a script of the repository with this name runs checks, such as
// `make test`. Only the output says which ones.
func IsCheckScript(program, subcommand string) bool {
	return checkScript.MatchString((&Command{Program: program, Subcommand: subcommand}).script())
}

// readers only show something. The value has the options that make them write.
var readers = map[string][]string{
	"awk": {"-i"}, "bat": nil, "cat": nil, "cut": nil, "date": nil, "df": nil, "diff": nil, "du": nil,
	"echo": nil, "egrep": nil, "fd": {"-x", "-X", "--exec", "--exec-batch"}, "fgrep": nil,
	"file": nil, "find": {"-delete", "-exec", "-execdir", "-ok"}, "grep": nil, "head": nil,
	"jq": nil, "less": nil, "ls": nil, "nl": nil, "printenv": nil, "printf": nil, "ps": nil,
	"pwd": nil, "readlink": nil, "realpath": nil, "rg": nil, "sed": {"-i", "-Ei", "-ni", "-ri", "--in-place"},
	"sort": {"-o"}, "stat": nil, "strings": nil, "tail": nil, "tr": nil, "tree": nil, "type": nil,
	"uname": nil, "uniq": nil, "wc": nil, "which": nil, "whoami": nil, "xxd": nil, "yq": {"-i"},
}

var readingSubcommands = map[string][]string{
	"cargo":   {"metadata", "tree"},
	"docker":  {"images", "info", "inspect", "logs", "ps", "version", "compose logs", "compose ps"},
	"gh":      {"issue list", "issue view", "pr checks", "pr diff", "pr list", "pr view", "repo view", "run list", "run view"},
	"git":     {"blame", "describe", "diff", "grep", "log", "ls-files", "rev-parse", "shortlog", "show", "status"},
	"go":      {"doc", "list", "version"},
	"kubectl": {"describe", "get", "logs"},
	"npm":     {"list", "ls", "outdated", "view"},
	"pip":     {"freeze", "list", "show"},
	"pnpm":    {"list", "ls", "outdated", "why"},
}

func (c *Command) readsOnly() bool {
	if c.writesTo != "" && c.writesTo != "/dev/null" {
		return false
	}
	if slices.Contains(readingSubcommands[c.Program], c.Subcommand) {
		return true
	}
	if c.shortens() {
		// `tee` with a file writes it.
		return c.Program != "tee" || optionsEnd(c.Args, nil) == len(c.Args)
	}
	writing, known := readers[c.Program]
	return known && !slices.ContainsFunc(c.Args, func(arg string) bool {
		return slices.ContainsFunc(writing, func(option string) bool { return strings.HasPrefix(arg, option) })
	})
}

// preparations only set up the shell for the other commands.
var preparations = []string{
	".", ":", "[", "cd", "exit", "export", "false", "popd", "pushd", "set", "shopt", "sleep",
	"source", "test", "true", "trap", "ulimit", "umask", "unset", "wait",
}

func (c *Command) prepares() bool { return slices.Contains(preparations, c.Program) }

// shortens is true for a command at the end of a pipe that leaves out lines or stores them,
// and changes none.
func (c *Command) shortens() bool {
	return c.readsPipe && slices.Contains([]string{"cat", "head", "less", "tail", "tee"}, c.Program)
}
