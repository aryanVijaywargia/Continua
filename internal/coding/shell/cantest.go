package shell

import (
	"slices"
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
	// installers print and run nothing of the project with one of quietSubcommands.
	installers = []string{"apt", "apt-get", "brew", "bun", "bundle", "cargo", "go", "npm", "pip", "pip3", "pnpm", "poetry", "uv", "yarn"}
	// onGitHub are the calls of gh that change something there, and show nothing of a check.
	onGitHub = []string{"pr create", "pr edit", "pr comment", "issue create", "issue edit", "issue comment"}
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

func (c *Command) canTest() CanTest {
	if known := directTool(c); known != nil {
		if known.nothing != nil || slices.Contains(mayRunTests, known.name) && !slices.Contains(quietSubcommands, c.Subcommand) {
			return MayTest
		}
		return NoTest
	}
	switch c.Program {
	case "git":
		if slices.Contains([]string{"commit", "push"}, c.Subcommand) {
			return ByHook
		}
		return NoTest
	case "gh":
		if slices.Contains(onGitHub, c.Subcommand) {
			return NoTest
		}
		return MayTest // It can show how the tests ran on GitHub.
	case "find":
		if !c.isQuiet() {
			return MayTest
		}
	}
	isInstall := slices.Contains(installers, c.Program) && c.Subcommand != "generate" && (c.Subcommand == "add" || slices.Contains(quietSubcommands, c.Subcommand))
	if isInstall || c.readsOnly() || c.prepares() || c.shortens() || c.editsFiles() || slices.Contains(quietPrograms, c.Program) {
		return NoTest
	}
	return MayTest
}
