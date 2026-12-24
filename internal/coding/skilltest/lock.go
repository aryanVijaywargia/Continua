// Package skilltest runs one task of a skill test: Claude Code in a copy of a project, with settings that keep
// it in there. What the runs say about the skill is the part of internal/coding/verdict.
//
// The lock is Claude Code's own: its sandbox for shell commands, its permission rules for the other tools. The
// makers say that it is no wall against an attacker. So a skill of a stranger does not belong in a test, and a
// person must see what a run can still read (Lock.Settings) before the first one starts.
package skilltest

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ErrLock is for a test that can't be locked in, and so must not start.
var ErrLock = errors.New("the test can't be locked in")

// Lock is the place of one run, and what it must not see.
type Lock struct {
	// Run is the folder of the copy, the only one that the run may write to.
	Run string
	// Home is the home folder of the person. Claude Code closes the rest of it for the run, but not other
	// folders of the computer, such as /tmp. So Run must be in it, and the files of other runs too.
	Home string
	// Person says what is open and what is secret in the settings of the person.
	Person *Person
	// Closed are more folders that the run must not read, such as the real project.
	Closed []string
	// Off is a skill that the person has for all projects and that this run must not have. Its folder is then one of
	// the closed ones, which Claude Code tells the agent. So a run on this side can know its name, but not more.
	Off string
	// Supplies are what the run can read in the home folder, when the project needs something there.
	Supplies *Supplies

	// variables are those of Claude Code itself. They win over the ones in the settings of the person and the project.
	variables map[string]string
}

// tempRoots are where a run gets a folder for the files that commands put away for a moment. It can't be in the
// home folder: with a path of more than about 30 letters Claude Code takes the folder of all its sessions instead,
// and says nothing. The rest of these places is closed for a run, because other runs and sessions put files there.
var tempRoots = []string{"/tmp", "/private/tmp"}

// AnyTemp is for Lock.Settings when nothing will run, only to see if the settings can be made.
var AnyTemp = filepath.Join(tempRoots[0], "c-0")

// longestTemp has room to the 35 letters that Claude Code 2.1.356 took on Linux for the user 0.
const longestTemp = 28

// private are the places in the home folder that hold the work or the sign-ins of the person. The first group is
// in the folder of Claude Code, which it leaves readable for a run.
var (
	privateConfig = []string{"projects", "plugins", "history.jsonl", ".credentials.json", "settings.json", "remote-settings.json", "file-history", "todos"}
	private       = []string{
		".claude.json", ".codex", ".agents", ".continua", ".ssh", ".aws", ".azure", ".okta", ".gnupg", ".vault-token",
		".terraform.d", ".terraformrc", ".npmrc", ".pypirc", ".netrc", ".git-credentials", ".config/gh", ".config/gcloud",
		".pgpass", ".gitconfig", ".config/git", // Claude Code opens those of Git for each run, and they can have a token.
		".docker", ".kube",
	}
)

// tools are those that a run has. The others reach out of the copy: they write to other sessions of the person,
// search the internet or start work for later.
var tools = []string{
	"Agent", "Bash", "BashOutput", "Edit", "Glob", "Grep", "KillShell", "NotebookEdit", "Read", "Skill", "TaskOutput", "TaskStop",
	"Task", "TaskCreate", "TaskGet", "TaskList", "TaskUpdate", "TodoWrite", "ToolSearch", "Write",
}

// signIn are the variables that Claude Code needs and that its commands must not see. The last one is its own.
var signIn = []string{
	"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_CUSTOM_HEADERS", "ANTHROPIC_BASE_URL",
	"CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_MESSAGING_TOKEN",
}

// needed are the variables that a run gets when the person has them. No other gets in: not a token of a
// server, and not the address of a database.
var needed = append([]string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "CLAUDE_CONFIG_DIR",
	"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "NODE_EXTRA_CA_CERTS",
}, signIn...)

// Settings are the settings for the run, for claude --settings. They only take away: a list in the settings of
// the person is joined with the one here, so a setting of theirs that opens the lock is an error. The folder temp
// is only for this run.
func (l *Lock) Settings(temp string) ([]byte, error) {
	if err := l.Person.checkOpenings(); err != nil {
		return nil, err
	}
	closed := l.closed()
	for _, path := range append([]string{l.Run, l.Home, temp}, closed...) {
		// The rules are patterns, so a name with a sign of one would close another folder than it says.
		if !canBeRule(path) {
			return nil, fmt.Errorf("%w: the rules can't have the folder %q", ErrLock, path)
		}
	}
	if !isIn(l.Home, l.Run) || l.Run == l.Home {
		return nil, fmt.Errorf("%w: %s is not in the home folder, where Claude Code closes the rest for a run", ErrLock, l.Run)
	}
	if !slices.Contains(tempRoots, filepath.Dir(temp)) || len(temp) > longestTemp {
		return nil, fmt.Errorf("%w: Claude Code would not use %s for the files of its commands", ErrLock, temp)
	}
	if IsClosedForAgents(l.Run) {
		return nil, fmt.Errorf("%w: %s is below a folder such as .claude, where agents can't write files", ErrLock, l.Run)
	}
	// The tools that a run does not have are denied too, for a version that takes them for its own.
	deny := []string{
		"WebFetch", "WebSearch", "SendMessage", "ListAgents", "Artifact", "RemoteTrigger", "CronCreate", "ScheduleWakeup",
		"Bash(git push *)", "Bash(gh *)",
	}
	for _, path := range slices.Concat(closed, l.temps()) {
		if isIn(path, l.Run) {
			return nil, fmt.Errorf("%w: %s is in %s, which the run must not read", ErrLock, l.Run, path)
		}
	}
	for _, path := range closed {
		// A rule for a path from the root of the computer starts with two slashes.
		deny = append(deny, "Edit(/"+path+"/**)")
		if path == filepath.Join(l.Person.Config, "projects") {
			// Claude Code puts the long output of a command there and tells the agent to read it. Without a rule it
			// opens only the folder of this run, and the setting below closes the others.
			continue
		}
		deny = append(deny, "Read(/"+path+")", "Read(/"+path+"/**)")
	}
	// The rules of the project came with the copy.
	project, err := readSettings(filepath.Join(l.Run, ".claude", "settings.json"))
	if err != nil {
		return nil, err
	}
	pages := append(append([]string{}, l.Person.domains...), project.domains()...) // Never null, which Claude Code refuses.
	variables := make([]map[string]string, 0, len(l.Person.variables))
	for _, name := range l.Person.variables {
		variables = append(variables, map[string]string{"name": name, "mode": "deny"})
	}
	settings := map[string]any{
		"disableAllHooks":     true,
		"crossSessionInbound": "refuse",
		"sandbox": map[string]any{
			"enabled":                  true,
			"failIfUnavailable":        true,
			"allowUnsandboxedCommands": false,
			"autoAllowBashIfSandboxed": true,
			"network":                  map[string]any{"strictAllowlist": true, "allowedDomains": []string{}, "deniedDomains": pages},
			"filesystem": map[string]any{
				"denyRead": slices.Concat(closed, l.temps()), "allowRead": append(l.open(closed), temp), "allowWrite": []string{temp},
			},
			"credentials": map[string]any{"envVars": variables},
		},
		"permissions": map[string]any{
			"blockReadsOutsideWorkingDirectories":  true,
			"blockWritesOutsideWorkingDirectories": true,
			// An agent file in the project can ask for a mode of its own.
			"disableAutoMode":              "disable",
			"disableBypassPermissionsMode": "disable",
			// Bash by name: without it commands such as "A=1 make" are refused, though they are in the sandbox.
			"allow": []string{
				"Bash", "Skill", "Agent", "Read(/" + l.Run + "/**)", "Edit(/" + l.Run + "/**)", "Read(/" + temp + "/**)", "Edit(/" + temp + "/**)",
				// The files of the person's skills, which each session can read. The one that is off is closed below.
				"Read(/" + filepath.Join(l.Person.Config, "skills") + "/**)",
			},
			"deny": deny,
		},
	}
	if l.variables != nil {
		settings["env"] = l.variables
	}
	if l.Off != "" {
		settings["skillOverrides"] = map[string]string{l.Off: "off"}
	}
	return json.MarshalIndent(settings, "", " ")
}

// canBeRule says if the rules can have a path.
func canBeRule(path string) bool {
	return filepath.IsAbs(path) && path == filepath.Clean(path) && !strings.ContainsAny(path, "*?[]{}()!\\\n")
}

// open are the places of the supplies. None of them is in a closed folder, or has one in it: an open one would win.
func (l *Lock) open(closed []string) []string {
	if l.Supplies == nil {
		return []string{} // Never null, which Claude Code refuses.
	}
	return slices.DeleteFunc(append([]string{}, l.Supplies.Open...), func(path string) bool {
		return slices.ContainsFunc(closed, func(shut string) bool { return isIn(shut, path) || isIn(path, shut) })
	})
}

func (l *Lock) closed() []string {
	closed := append(slices.Clone(l.Closed), Private(l.Home, l.Person.Config)...)
	if l.Off != "" {
		closed = append(closed, filepath.Join(l.Person.Config, "skills", l.Off))
	}
	return closed
}

// temps are the folders where all programs of the person put files for a moment.
func (l *Lock) temps() []string {
	if l.Person.temp == "" || slices.ContainsFunc(tempRoots, func(root string) bool { return isIn(root, l.Person.temp) }) {
		return tempRoots
	}
	return append(slices.Clone(tempRoots), l.Person.temp)
}

// Check looks for what makes a lock impossible, before anything runs: settings that open it, and the folders between
// the home folder and the run. Claude Code reads the instructions in them, so a run in a repository would start with
// those of another project.
func (l *Lock) Check() error {
	if err := l.Person.checkOpenings(); err != nil {
		return err
	}
	for folder := filepath.Dir(l.Run); folder != l.Home && isIn(l.Home, folder); folder = filepath.Dir(folder) {
		for _, name := range []string{"CLAUDE.md", "CLAUDE.local.md", ".claude", ".git"} {
			if _, err := os.Lstat(filepath.Join(folder, name)); err == nil {
				return fmt.Errorf("%w: %s has a %s, which the run would use", ErrLock, folder, name)
			}
		}
	}
	return checkSettings(l.Run) // They came with the copy.
}

// CanHold does all of this before there is a copy of the project, so that nobody waits for a lock that can't close.
func (l *Lock) CanHold(project string) error {
	if _, err := l.Settings(AnyTemp); err != nil {
		return err
	}
	if err := l.Check(); err != nil {
		return err
	}
	return checkSettings(project)
}

// checkSettings looks in the settings of a project for what opens the lock.
func checkSettings(folder string) error {
	project, err := openingsIn(filepath.Join(folder, ".claude", "settings.json"), false)
	if err != nil {
		return err
	}
	if len(project) > 0 {
		return fmt.Errorf("%w: %s in %s lets commands out", ErrLock, project[0].Setting, project[0].File)
	}
	return nil
}

// isIn says if path is the folder or in it.
func isIn(folder, path string) bool {
	rel, err := filepath.Rel(folder, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// environment is what a run gets of the variables of the person.
func environment(all []string, temp string) []string {
	kept := []string{
		// Not CLAUDE_CODE_SUBPROCESS_ENV_SCRUB: it turns off the approval of commands in the sandbox, so that an
		// agent could run none. The settings of the lock keep the secrets from the commands.
		"CLAUDE_CODE_TMPDIR=" + temp,
		"TMPDIR=" + temp,
		"TMPPREFIX=" + temp + "/zsh",          // Where zsh puts a text that a command has in itself.
		"CLAUDE_CODE_MAX_RETRIES=3",           // At a limit, ten would only use more of it.
		"GIT_CONFIG_GLOBAL=" + os.DevNull,     // The real one is closed, and Git can stop when it can't read it.
		"CLAUDE_CODE_DISABLE_AUTO_MEMORY=1",   // What one run learned must not help the next one.
		"DISABLE_AUTOUPDATER=1",               // Both sides need the same version.
		"NPM_CONFIG_USERCONFIG=" + os.DevNull, // The real one is closed, and npm stops when it can't read it.
		"PIP_CONFIG_FILE=" + os.DevNull,
		// The caches of the person have parts of their other projects.
		"NPM_CONFIG_CACHE=" + temp + "/npm",
		"PIP_CACHE_DIR=" + temp + "/pip",
		"UV_CACHE_DIR=" + temp + "/uv",
		"GOCACHE=" + temp + "/go-build",
		"GOLANGCI_LINT_CACHE=" + temp + "/golangci-lint",
		"GOPATH=" + temp + "/go",
		"TEST_TELEMETRY_DIR=" + temp + "/go-telemetry", // Where Go counts its uses. Each command complains when it can't.
		"GOENV=off",   // It is closed, and can have the address of a private server.
		"GOPROXY=off", // Nothing can be loaded, and this says it at once.
	}
	for _, variable := range all {
		if name, _, _ := strings.Cut(variable, "="); slices.Contains(needed, name) {
			kept = append(kept, variable)
		}
	}
	return kept
}

// Private are the places in the home folder and in the folder of Claude Code that no run for Continua may read.
func Private(home, config string) []string {
	closed := make([]string, 0, len(private)+len(privateConfig))
	for _, name := range private {
		closed = append(closed, filepath.Join(home, name))
	}
	for _, name := range privateConfig {
		closed = append(closed, filepath.Join(config, name))
	}
	return closed
}

// CanBeRule says if the rules of Claude Code can have a path.
func CanBeRule(path string) bool { return canBeRule(path) }
