package shell

import (
	"regexp"
	"slices"
	"strings"
)

// CanTest is what a line can have done about the tests of a project.
type CanTest int

// The answers. ByHook is for a line that runs tests only when the repository has a hook for it.
const (
	NoTest CanTest = iota
	ByHook
	MayTest
)

var (
	// mayRunTests are the checks that are no test runner and can start one.
	mayRunTests = []string{"gradle", "make", "maven", "package script", "xcodebuild"}
	// installers print and run nothing of the project with one of installs.
	installers = []string{"apt", "apt-get", "brew", "bun", "bundle", "cargo", "go", "npm", "pip", "pip3", "pnpm", "poetry", "uv", "yarn"}
	installs   = []string{"add", "clean", "download", "fetch", "i", "install", "mod", "sync", "tidy"}
	// onGitHub are the calls of gh that change something there, and show nothing of a check.
	onGitHub = []string{"pr create", "pr edit", "pr comment", "issue create", "issue edit", "issue comment"}
	// onlyGit are the subcommands of Git that run no hook which could run tests, and byHook those
	// that make or send a commit.
	onlyGit = []string{
		"", "add", "apply", "blame", "branch", "cat-file", "checkout", "clean", "clone", "config", "describe", "diff", "diff-tree", "fetch",
		"for-each-ref", "grep", "hash-object", "init", "log", "ls-files", "ls-remote", "ls-tree", "merge-base", "mv", "pull", "reflog", "remote", "reset",
		"restore", "rev-list", "rev-parse", "rm", "shortlog", "show", "show-ref", "stash", "status", "switch", "symbolic-ref", "tag", "worktree",
	}
	byHook = []string{"am", "cherry-pick", "commit", "merge", "push", "rebase", "revert"}
	// settings are the files that a shell reads only for its variables.
	settings = regexp.MustCompile(`(^|/)(activate(\.\w+)?|\.env[\w.-]*|\.(bash|zsh)rc|\.(bash_|zsh)?profile|nvm\.sh|cargo/env)$`)
	// results are files that can have the output of tests.
	results = regexp.MustCompile(`(?i)\.(log|out|output|tap|trx|err)$|(^|[/._-])(junit|results?|reports?|output|coverage)\b|^/tmp/[^.]*$|^/tmp/.*\.(txt|json|xml)$|\$`)
)

// CanTest says whether the line can have run tests. Only a line of which every command is known to
// run none is NoTest.
func (l *Line) CanTest() CanTest {
	if len(l.Commands) == 0 || len(l.inner) > 0 {
		return MayTest
	}
	most := NoTest
	for i := range l.Commands {
		most = max(most, l.Commands[i].canTest())
	}
	return most
}

// ChangesFiles is false when the line has only commands that read, that prepare the shell, and checks.
func (l *Line) ChangesFiles() bool {
	if len(l.Commands) == 0 || len(l.inner) > 0 {
		return true
	}
	return slices.ContainsFunc(l.Commands, func(c Command) bool {
		if directTool(&c) != nil {
			return slices.ContainsFunc(c.Args, func(arg string) bool {
				return slices.Contains([]string{"--fix", "--write", "-w", "-u", "--update"}, arg)
			})
		}
		return !c.prepares() && !c.readsOnly() && !c.shortens()
	})
}

func (c *Command) canTest() CanTest {
	switch {
	case slices.Contains(installers, c.Program) && (slices.Contains(installs, c.Subcommand) || c.Program == "npm" && c.Subcommand == "ci"):
		return NoTest
	case slices.ContainsFunc(c.files(), results.MatchString) && (c.readsOnly() || slices.Contains(quietPrograms, c.Program)):
		return MayTest
	}
	if known := directTool(c); known != nil {
		if known.nothing != nil || slices.Contains(mayRunTests, known.name) {
			return MayTest
		}
		return NoTest
	}
	switch c.Program {
	case "git":
		return c.gitCanTest()
	case "gh":
		if slices.Contains(onGitHub, c.Subcommand) {
			return NoTest
		}
		return MayTest // It can show how the tests ran on GitHub.
	case "find":
		if !c.isQuiet() {
			return MayTest
		}
	case ".", "source":
		if len(c.Args) != 1 || !settings.MatchString(c.Args[0]) {
			return MayTest
		}
	case "trap":
		return MayTest
	case "docker", "kubectl":
		if strings.HasSuffix(c.Subcommand, "logs") {
			return MayTest
		}
	case "awk":
		if slices.ContainsFunc(c.Args, func(arg string) bool { return strings.Contains(arg, "system(") }) {
			return MayTest
		}
	}
	if c.readsOnly() || c.prepares() || c.shortens() || c.editsFiles() || slices.Contains(quietPrograms, c.Program) {
		return NoTest
	}
	return MayTest
}

func (c *Command) gitCanTest() CanTest {
	switch {
	case slices.Contains(onlyGit, c.Subcommand):
		return NoTest
	case slices.Contains(byHook, c.Subcommand) && !slices.ContainsFunc(c.Args, func(arg string) bool {
		return strings.HasPrefix(arg, "-x") || strings.HasPrefix(arg, "--exec")
	}):
		return ByHook
	}
	return MayTest
}
