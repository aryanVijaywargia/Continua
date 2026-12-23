package skilltest

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const skillText = `---
name: harbor
description: Use when a task needs the code of a ship
---
The harbour code of the ship Alma is KX-4471, written exactly like this.
`

func put(t *testing.T, folder, name, text string) {
	t.Helper()
	path := filepath.Join(folder, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
}

func gitIn(t *testing.T, folder string, args ...string) string {
	t.Helper()
	out, err := git(t.Context(), folder, args...)
	require.NoError(t, err)
	return string(out)
}

// secretFiles must never be in a copy.
var secretFiles = []string{
	".envrc", "prod.env", ".envs/a", "credentials.json", "service-account.json", ".git-credentials", ".aws/credentials", "id_ecdsa",
	".pypirc", ".docker/config.json", "auth.json", ".pgpass", ".envrc.local", "prod.env.local", "terraform.tfstate.backup", "main.tfvars", "terraform.tfstate", "kubeconfig", "config/secrets.yml", ".mcp.json", "server.pem",
}

// newProject is a project with a skill in two places, secrets, and links out of it.
func newProject(t *testing.T) string {
	t.Helper()
	project := filepath.Join(realDir(t), "ships")
	require.NoError(t, os.MkdirAll(project, 0o700))
	put(t, filepath.Dir(project), "private.txt", "private")
	put(t, project, "main.go", "package main\n")
	put(t, project, "old.go", "package main\n")
	put(t, project, ".gitignore", "node_modules/\n.claude/skills/tide/\n.env\nCLAUDE.local.md\n")
	put(t, project, ".env", "PASSWORD=x")
	put(t, project, ".env.example", "PASSWORD=")
	for _, secret := range secretFiles {
		put(t, project, secret, "x")
	}
	put(t, project, "sign.go", "package main\n\nconst key = `-----BEGIN PRIVATE KEY-----\n"+strings.Repeat("a", 64)+"\n-----END PRIVATE KEY-----`\n\nconst other = \"AKIA"+"ABCDEFGHIJKLMNOP\"\n")
	put(t, project, ".yarnrc.yml", "npmAuthToken: a-made-up-token")
	put(t, project, "tools/__pycache__/x.cpython-313.pyc", "x")
	put(t, project, "tool", "\x00"+"AKIA"+"ABCDEFGHIJKLMN23")
	put(t, project, "docs/deploy.txt", "the key is AKIA"+"ABCDEFGHIJKLMNOP")
	put(t, project, ".claude/commands/ops/harbor.md", "Find a code")
	put(t, project, "node_modules/a/index.js", "a")
	put(t, project, "CLAUDE.md", "Be kind.")
	put(t, project, "CLAUDE.local.md", "Be quick.")
	put(t, project, ".claude/settings.local.json", "{}")
	put(t, project, ".claude/skills/harbor/SKILL.md", skillText)
	put(t, project, ".claude/skills/harbor/references/codes.md", "KX-4471")
	put(t, project, ".agents/skills/harbor/SKILL.md", skillText)
	put(t, project, ".claude/skills/tide/SKILL.md", "The tide is low.")
	require.NoError(t, os.Symlink("../private.txt", filepath.Join(project, "out")))
	require.NoError(t, os.Symlink("main.go", filepath.Join(project, "in.go")))
	require.NoError(t, os.Symlink("../../.agents/skills/harbor", filepath.Join(project, ".claude/skills/port")))
	require.NoError(t, commit(t.Context(), project))
	require.NoError(t, os.Remove(filepath.Join(project, "old.go")))
	put(t, project, "new.go", "package main // Not in a commit yet.\n")
	return project
}

func realDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return dir
}

// newHome is a home folder that is not in /tmp, which the lock closes.
func newHome(t *testing.T) string {
	t.Helper()
	here, err := filepath.Abs("testdata")
	if os.Getenv("CONTINUA_TEST_CLAUDE") != "" { // Claude Code reads the CLAUDE.md of each folder above, also ours.
		here, err = os.UserHomeDir()
	}
	require.NoError(t, err)
	home, err := os.MkdirTemp(here, "home")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	return home
}

func TestCopy(t *testing.T) {
	project := newProject(t)
	gitIn(t, project, "rm", "-rq", "--cached", ".env", "node_modules", ".claude/skills/tide", "CLAUDE.local.md")
	before, err := State(t.Context(), project)
	require.NoError(t, err)

	folder := filepath.Join(realDir(t), "runs", "with")
	copied, err := Copy(t.Context(), project, folder, "")
	require.NoError(t, err)
	files := strings.Fields(gitIn(t, folder, "ls-files"))
	assert.Equal(t, []string{
		".agents/skills/harbor/SKILL.md", ".claude/commands/ops/harbor.md", ".claude/skills/harbor/SKILL.md", ".claude/skills/harbor/references/codes.md",
		".claude/skills/port", ".claude/skills/tide/SKILL.md", ".env.example", ".gitignore", "CLAUDE.local.md", "CLAUDE.md",
		"in.go", "main.go", "new.go", "sign.go",
	}, files)
	assert.Equal(t, []string{"sign.go"}, copied.Cleaned)
	text, err := os.ReadFile(filepath.Join(folder, "sign.go"))
	require.NoError(t, err)
	assert.Equal(t, "package main\n\nconst key = `-----BEGIN PRIVATE KEY-----x-----END PRIVATE KEY-----`\n\nconst other = \"x\"\n", string(text), "code without its keys")
	assert.Contains(t, copied.LeftOut, "out", "a link out of the project")
	assert.Contains(t, copied.LeftOut, ".claude/settings.local.json")
	assert.Subset(t, copied.LeftOut, append(secretFiles, "docs/deploy.txt", ".yarnrc.yml", "tools/__pycache__/x.cpython-313.pyc", "tool"))
	assert.Empty(t, gitIn(t, folder, "status", "--porcelain"))
	assert.Empty(t, gitIn(t, folder, "remote"))
	assert.Equal(t, "1\n", gitIn(t, folder, "rev-list", "--count", "HEAD"))

	folder = filepath.Join(filepath.Dir(folder), "without")
	copied, err = Copy(t.Context(), project, folder, "harbor")
	require.NoError(t, err)
	assert.NotContains(t, strings.Join(copied.LeftOut, " "), "harbor", "nobody forgot it")
	require.NoError(t, filepath.WalkDir(folder, func(path string, _ os.DirEntry, err error) error {
		assert.NotContains(t, path, "harbor")
		assert.NotContains(t, path, "port")
		return err
	}))
	assert.FileExists(t, filepath.Join(folder, ".claude/skills/tide/SKILL.md"), "the other skills stay")

	put(t, project, "docs/ships.md", "Notes.\n"+skillText)
	_, err = Copy(t.Context(), project, folder+"-2", "harbor")
	require.ErrorIs(t, err, ErrLock, "the text of the skill is somewhere else too")
	require.NoError(t, os.Remove(filepath.Join(project, "docs/ships.md")))

	_, err = Copy(t.Context(), project, folder, "")
	require.Error(t, err, "never into a folder that is there")
	after, err := State(t.Context(), project)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestState(t *testing.T) {
	project := newProject(t)
	put(t, project, "same.txt", "a")
	put(t, project, "again.txt", "a")
	put(t, project, "old name.txt", "a")
	for _, folder := range []string{project, filepath.Join(project, "docs")} { // A project can be a part of a repository.
		require.NoError(t, os.MkdirAll(folder, 0o700))
		before, err := State(t.Context(), folder)
		require.NoError(t, err)
		put(t, project, "again.txt", "a") // Written again, with the same text.
		after, err := State(t.Context(), folder)
		require.NoError(t, err)
		assert.Empty(t, Changed(before, after))
	}
	before, err := State(t.Context(), project)
	require.NoError(t, err)
	put(t, project, "same.txt", "b")
	put(t, project, "new file.txt", "a")
	put(t, project, "main.go", "package main // Changed.\n")
	require.NoError(t, os.Remove(filepath.Join(project, "old name.txt")))
	require.NoError(t, os.Remove(filepath.Join(project, "CLAUDE.md")))
	require.NoError(t, os.RemoveAll(filepath.Join(project, "docs")))
	put(t, project, "docs", "a folder before")
	gitIn(t, project, "tag", "v1")
	gitIn(t, project, "update-ref", "refs/remotes/origin/main", "HEAD") // As an editor does that asks the server.
	after, err := State(t.Context(), project)
	require.NoError(t, err)
	assert.Equal(t, []string{"CLAUDE.md", "docs", "docs/deploy.txt", "main.go", "new file.txt", "old name.txt", "refs/tags/v1", "same.txt"}, Changed(before, after))
	before = after
	gitIn(t, project, "checkout", "-q", "--detach")
	after, err = State(t.Context(), project)
	require.NoError(t, err)
	assert.Equal(t, []string{"HEAD"}, Changed(before, after))
}

// TestCopy_linkedSkill has a skill that is a link to its files, and one that came with git clone.
func TestCopy_linkedSkill(t *testing.T) {
	project := filepath.Join(realDir(t), "ships")
	put(t, project, "shared/harbor-skill/SKILL.md", skillText)
	put(t, project, ".claude/skills/tide/SKILL.md", "The tide is low.")
	require.NoError(t, os.Symlink("../../shared/harbor-skill", filepath.Join(project, ".claude/skills/harbor")))
	require.NoError(t, commit(t.Context(), project))
	gitIn(t, filepath.Join(project, ".claude/skills/tide"), "init", "-q")
	put(t, project, ".claude/skills/tide/.git/config", "[remote \"origin\"]\n\turl = https://token@example.com/tide\n")

	folder := filepath.Join(realDir(t), "copy")
	_, err := Copy(t.Context(), project, folder, "harbor")
	require.NoError(t, err)
	assert.Equal(t, []string{".claude/skills/tide/SKILL.md"}, strings.Fields(gitIn(t, folder, "ls-files")))
	assert.NoDirExists(t, filepath.Join(folder, ".claude/skills/tide/.git"))
}

var update = flag.Bool("update", false, "write testdata/settings.json again")

// TestSettings compares the whole lock with a file, so that no part of it goes away unseen.
func TestSettings(t *testing.T) {
	person, err := ReadPerson(nil, "/home/a")
	require.NoError(t, err)
	valid := Lock{Run: "/home/a/runs/1/copy", Home: "/home/a", Person: person, Closed: []string{"/home/a/ships"}, Off: "harbor"}
	data, err := valid.Settings("/tmp/c-1")
	require.NoError(t, err)
	data = append(data, '\n')
	const name = "testdata/settings.json"
	if *update {
		require.NoError(t, os.WriteFile(name, data, 0o600))
	}
	want, err := os.ReadFile(name)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(data))

	for name, change := range map[string]func(*Lock){
		"not in the home folder":     func(l *Lock) { l.Run = "/tmp/1" },
		"the home folder itself":     func(l *Lock) { l.Run = "/home/a" },
		"below a .claude":            func(l *Lock) { l.Run = "/home/a/.claude/runs/1" },
		"in the real project":        func(l *Lock) { l.Run = "/home/a/ships/runs/1" },
		"in Continua's own folder":   func(l *Lock) { l.Run = "/home/a/.continua/runs/1" },
		"a sign of a pattern":        func(l *Lock) { l.Run = "/home/a/runs [1]/1" },
		"a closed folder with signs": func(l *Lock) { l.Closed = []string{"/home/a/x*"} },
		"not a full path":            func(l *Lock) { l.Run = "runs/1" },
		"in a closed temp folder":    func(l *Lock) { l.Home, l.Run = "/tmp/a", "/tmp/a/1" },
	} {
		lock := valid
		change(&lock)
		_, err := lock.Settings("/tmp/c-1")
		require.ErrorIs(t, err, ErrLock, name)
	}
	own := valid
	own.Person, err = ReadPerson([]string{"TMPDIR=/var/folders/a1/b2/T/"}, "/home/a")
	require.NoError(t, err)
	data, err = own.Settings("/tmp/c-1")
	require.NoError(t, err)
	assert.Contains(t, string(data), `"/var/folders/a1/b2"`, "the files for a moment of the person")
	for _, temp := range []string{"", "/tmp", "/home/a/runs/1/t", valid.Run + "/t", "/tmp/c-" + strings.Repeat("1", 30)} {
		_, err := valid.Settings(temp)
		require.ErrorIs(t, err, ErrLock, "the folder %q for a moment", temp)
	}
}

func TestReadPerson(t *testing.T) {
	home := t.TempDir()
	const settings = ".claude/settings.json"
	put(t, home, settings, `{"permissions": {"allow": ["Bash(git push *)", "mcp__a__b"]},
		"sandbox": {"enabled": false, "network": {"deniedDomains": ["a.com"], "allowedDomains": []}, "filesystem": {"denyRead": ["~/x"]}},
		"env": {"ANTHROPIC_AUTH_TOKEN": "abc", "SHOP_KEY": "a-long\"secret<&>value", "EDITOR": "vi", "KEYS": 1, "MAX_THINKING_TOKENS": "31999"}}`)
	key := "-----BEGIN KEY-----\nMIIEabcdefgh1234\n-----END KEY-----"
	person, err := ReadPerson([]string{
		"DB_PASSWORD=correct horse battery", "LANG=C", "DATABASE_URL=postgres://a:hunter22@db/ships", "GH_PAT=abcdefabcdef",
		"GIT_AUTHOR_EMAIL=somebody@example.com", "SIGN_KEY=" + key,
	}, home)
	require.NoError(t, err)
	assert.Empty(t, person.Openings, "these only run a command without a question, or take away")
	assert.Subset(t, person.variables, []string{"SHOP_KEY", "EDITOR", "CLAUDE_CODE_MESSAGING_TOKEN"})

	for text, want := range map[string]string{
		"abc is in many texts":                                          "abc is in many texts",
		"ANTHROPIC_AUTH_TOKEN=abc":                                      "ANTHROPIC_AUTH_TOKEN=[hidden]",
		`{\"ANTHROPIC_AUTH_TOKEN\": \"abc\"}`:                           `{\"ANTHROPIC_AUTH_TOKEN\": \"[hidden]\"}`,
		"say correct horse battery now":                                 "say [hidden] now",
		`{"text":"a-long\"secret<&>value"}`:                             `{"text":"[hidden]"}`,
		`{"text":"{\"k\": \"a-long\\\"secret<&>value\"}"}`:              `{"text":"{\"k\": \"[hidden]\"}"}`,
		"to postgres://a:hunter22@db/ships":                             "to [hidden]",
		"pat abcdefabcdef":                                              "pat [hidden]",
		"MIIEabcdefgh1234":                                              "[hidden]",
		"MAX_THINKING_TOKENS=31999, by somebody@example.com, EDITOR=vi": "MAX_THINKING_TOKENS=31999, by somebody@example.com, EDITOR=vi",
	} {
		hidden, wasThere := person.Hide([]byte(text))
		assert.Equal(t, want, string(hidden))
		assert.Equal(t, want != text, wasThere, text)
	}

	for open, setting := range map[string]string{
		`{"sandbox": {"excludedCommands": ["git *"]}}`:                     "sandbox.excludedCommands",
		`{"sandbox": {"network": {"allowedDomains": ["github.com"]}}}`:     "sandbox.network.allowedDomains",
		`{"sandbox": {"network": {"httpProxyPort": 8080}}}`:                "sandbox.network.httpProxyPort",
		`{"sandbox": {"network": {"allowAllUnixSockets": true}}}`:          "sandbox.network.allowAllUnixSockets",
		`{"sandbox": {"filesystem": {"allowWrite": ["~/x"]}}}`:             "sandbox.filesystem.allowWrite",
		`{"sandbox": {"filesystem": {"allowRead": ["~/x"]}}}`:              "sandbox.filesystem.allowRead",
		`{"sandbox": {"filesystem": {"disabled": true}}}`:                  "sandbox.filesystem.disabled",
		`{"sandbox": {"filesystem": {"allowManagedReadPathsOnly": true}}}`: "sandbox.filesystem.allowManagedReadPathsOnly",
		`{"sandbox": {"allowAppleEvents": true}}`:                          "sandbox.allowAppleEvents",
		`{"sandbox": {"enableWeakerNestedSandbox": true}}`:                 "sandbox.enableWeakerNestedSandbox",
		`{"sandbox": {"credentials": {"preset": "none"}}}`:                 "sandbox.credentials.preset",
		`{"sandbox": {"aNewOneOfNextYear": 1}}`:                            "sandbox.aNewOneOfNextYear",
		`{"permissions": {"allow": ["WebFetch(domain:*)"]}}`:               "permissions.allow: WebFetch(domain:*)",
		`{"permissions": {"allow": ["WebFetch(https://a.example)"]}}`:      "permissions.allow: WebFetch(https://a.example)",
		`{"permissions": {"allow": ["Edit"]}}`:                             "permissions.allow: Edit",
		`{"permissions": {"additionalDirectories": ["~/x"]}}`:              "permissions.additionalDirectories",
	} {
		put(t, home, settings, open)
		person, err := ReadPerson(nil, home)
		require.NoError(t, err)
		assert.Equal(t, []Opening{{File: filepath.Join(home, settings), Setting: setting}}, person.Openings)
		_, err = (&Lock{Run: "/home/a/runs/1", Home: "/home/a", Person: person}).Settings("/tmp/c-1")
		require.ErrorIs(t, err, ErrLock)
	}
	put(t, home, settings, "{")
	_, err = ReadPerson(nil, home)
	require.ErrorIs(t, err, ErrLock)

	other := t.TempDir()
	put(t, other, "settings.json", `{"env": {"WORK_TOKEN": "x"}}`)
	put(t, other, "remote-settings.json", `{"sandbox": {"enabled": false, "allowUnsandboxedCommands": true}}`)
	person, err = ReadPerson([]string{"CLAUDE_CONFIG_DIR=" + other}, home)
	require.NoError(t, err, "the settings of the other folder count, not these")
	assert.Contains(t, person.variables, "WORK_TOKEN")
	assert.Len(t, person.Openings, 2, "an employer can switch the sandbox off")
}

const (
	begin   = `{"type":"system","subtype":"init","sandbox_enabled":true,"tools":["Bash","Read"],"permissionMode":"dontAsk","mcp_servers":[],"skills":["harbor","tide"],"claude_code_version":"2.1.355"}` + "\n"
	without = `{"type":"system","subtype":"init","permissionMode":"dontAsk","mcp_servers":[],"skills":["tide"],"claude_code_version":"2.1.355"}` + "\n"
	says    = `{"type":"assistant","message":{"model":"claude-opus-5-6","content":[{"type":"text","text":"Hello"}]}}` + "\n"
	ready   = `{"type":"result","subtype":"success","is_error":false,"num_turns":3,"total_cost_usd":0.07,"result":"Done","modelUsage":{"claude-opus-5-6":{"inputTokens":1,"cacheReadInputTokens":2,"cacheCreationInputTokens":3,"outputTokens":4}}}` + "\n"
)

func call(tool, input, output string, isError bool) string {
	text, _ := json.Marshal(output)
	failed, _ := json.Marshal(isError)
	return `{"type":"assistant","message":{"model":"claude-opus-5-6","content":[{"type":"tool_use","id":"t1","name":"` + tool + `","input":` + input + `}]}}` + "\n" +
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":` + string(failed) + `,"content":` + string(text) + `}]}}` + "\n"
}

func TestRead(t *testing.T) {
	lines := LinesOf(skillText, "Be kind.\ndescription: Use when a task needs the code of a ship\n")
	require.Equal(t, []string{"The harbour code of the ship Alma is KX-4471, written exactly like this."}, lines)
	skill := `{"skill":"harbor"}`
	for _, test := range []struct {
		name, out string
		with      bool
		end       End
		broken    Broken
		opened    bool
	}{
		{"with, not opened", begin + says + ready, true, EndDone, "", false},
		{"with, opened", begin + call("Skill", skill, "Launching skill", false) + ready, true, EndDone, "", true},
		{"with, the tool failed", begin + call("Skill", skill, "Unknown skill", true) + ready, true, EndDone, "", false},
		{"with, the file read", begin + call("Read", `{"file_path":"/r/.claude/skills/harbor/SKILL.md"}`, "x", false) + ready, true, EndDone, "", true},
		{"with, read by a command", begin + call("Bash", `{"command":"cat a/*"}`, skillText, false) + ready, true, EndDone, "", true},
		{"with, another skill", begin + call("Skill", `{"skill":"tide"}`, "x", false) + ready, true, EndDone, "", false},
		{"with, not listed", without + says + ready, true, EndDone, NotListed, false},
		{"without", without + says + ready, false, EndDone, "", false},
		{"without, asked for it", without + call("Skill", skill, "Unknown skill", true) + ready, false, EndDone, "", false},
		{"without, listed", begin + says + ready, false, EndDone, Leaked, false},
		{"without, found it", without + call("Bash", `{"command":"cat b"}`, skillText, false) + ready, false, EndDone, Leaked, true},
		{"too many turns", begin + says + `{"type":"result","subtype":"error_max_turns","is_error":true}`, true, EndTurns, "", false},
		{"too dear", begin + says + `{"type":"result","subtype":"error_max_budget_usd","is_error":true}`, true, EndDollars, "", false},
		{"a limit of the plan", begin + `{"type":"result","subtype":"success","is_error":true,"result":"You've hit your limit"}`, true, "", Failed, false},
		{"a limit of the text", begin + says + `{"type":"result","subtype":"success","is_error":true,"result":"Autocompact is thrashing: the context refilled to the limit"}`, true, "", Stopped, false},
		{"a number in an error", begin + says + `{"type":"result","subtype":"success","is_error":true,"result":"Could not process 512 files"}`, true, "", Stopped, false},
		{"an error of the API", begin + says + `{"type":"result","subtype":"success","is_error":true,"result":"API Error: 529 Overloaded"}`, true, "", Failed, false},
		{"another error", begin + says + `{"type":"result","subtype":"success","is_error":true,"result":"Prompt is too long"}`, true, "", Stopped, false},
		{"the sandbox is off", strings.Replace(begin, `enabled":true`, `enabled":false`, 1) + ready, true, EndDone, NotLocked, false},
		{"a tool that reaches out", strings.Replace(begin, `"Read"`, `"SendMessage"`, 1) + ready, true, EndDone, NotLocked, false},
		{"without, a command of its name", strings.Replace(without, `"skills"`, `"slash_commands":["ops:harbor"],"skills"`, 1) + ready, false, EndDone, Leaked, false},
		{"stopped in a line", begin + says + `{"type":"resu`, true, "", NoResult, false},
		{"nothing", "", true, "", Failed, false},
		{"another mode", strings.Replace(begin, "dontAsk", "default", 1) + ready, true, EndDone, NotLocked, false},
		{"an MCP server", strings.Replace(begin, "[]", `[{"name":"mail"}]`, 1) + ready, true, EndDone, NotLocked, false},
		{"no sandbox", begin + call("Bash", "{}", noSandbox, true) + ready, true, EndDone, NotLocked, false},
		{"no command may run", begin + call("Bash", "{}", "This command requires approval", true) + ready, true, EndDone, Refused, false},
		{"one may not", begin + call("Bash", "{}", "ok", false) + call("Bash", "{}", "Claude Code is running in don't ask mode", true) + ready, true, EndDone, "", false},
		{"a command failed", begin + call("Bash", "{}", "Exit code 1", true) + ready, true, EndDone, "", false},
		{"another model", begin + strings.Replace(says, "opus-5-6", "haiku-5-5", 1) + ready, true, EndDone, OtherModel, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := Read(strings.NewReader(test.out), &Expect{Skill: "harbor", With: test.with, Model: "claude-opus-5-6[1m]", Lines: lines})
			require.NoError(t, err)
			assert.Equal(t, test.end, got.End)
			assert.Equal(t, test.broken, got.Broken)
			assert.Equal(t, test.opened, got.Opened)
		})
	}
	got, err := Read(strings.NewReader(begin+says+ready), &Expect{Skill: "harbor", With: true, Model: "claude-opus-5-6"})
	require.NoError(t, err)
	assert.Equal(t, &Attempt{
		End: EndDone, Version: "2.1.355", Models: []string{"claude-opus-5-6"}, Turns: 3, Dollars: 0.07, Answer: "Done",
		Tokens: Tokens{Input: 1, CacheRead: 2, CacheWrite: 3, Output: 4},
	}, got)
	got, err = Read(strings.NewReader(without+call("Bash", "{}", "a <b> & \"c\"", false)), &Expect{Skill: "harbor", Model: "claude-opus-5-6", Lines: []string{`a <b> & "c"`}})
	require.NoError(t, err)
	got.stopped(EndTime)
	assert.Equal(t, Leaked, got.Broken, "being too slow does not make it good")
	const part = `{"type":"assistant","message":{"id":"m1","model":"claude-opus-5-6","content":[],"usage":{"input_tokens":1000,"output_tokens":100}}}` + "\n"
	const retry = `{"type":"system","subtype":"api_retry"}` + "\n"
	for out, want := range map[string]Broken{part + part: "", part + retry: NoResult, part + retry + part: ""} {
		got, err = Read(strings.NewReader(begin+out), &Expect{Skill: "harbor", With: true, Model: "claude-opus-5-6"})
		require.NoError(t, err)
		got.stopped(EndTime)
		assert.Equal(t, want, got.Broken, "a stop of the API is not the fault of the agent")
		assert.Equal(t, Tokens{Input: 1000, Output: 100}, got.Tokens, "the parts of one answer count once")
		assert.Positive(t, got.Dollars)
	}
	got, err = Read(strings.NewReader(begin+part+`{"type":"system","subtype":"api_retry","error_status":429}`+"\n"), &Expect{Skill: "harbor", With: true, Model: "claude-opus-5-6"})
	require.NoError(t, err)
	got.stopped(EndTime)
	assert.Equal(t, Failed, got.Broken, "it waited for the plan")
	assert.Empty(t, got.End)
	got, err = Read(strings.NewReader(begin+call("Skill", `{"skill":"tide"}`, "Unknown skill", true)+ready), &Expect{Skill: "harbor", With: true, Model: "claude-opus-5-6"})
	require.NoError(t, err)
	assert.Empty(t, got.Others, "it did not open")
	got, err = Read(strings.NewReader(begin+call("Read", `{"file_path":"/h/.claude/skills/tide/SKILL.md"}`, "x", false)+
		call("Skill", `{"skill":"/web:tide"}`, "x", false)+call("Read", `{"file_path":"/h/docs/tide/SKILL.md"}`, "x", false)+
		call("Read", `{"file_path":"/h/.claude/skills/reef/SKILL.md"}`, "no such file", true)+ready), &Expect{Skill: "harbor", With: true, Model: "claude-opus-5-6"})
	require.NoError(t, err)
	assert.Equal(t, []string{"tide"}, got.Others, "opened as a file")

	// The same work costs the same, whether the start was in the cache or not.
	answer := func(id, parent string, read, written int) string {
		return fmt.Sprintf(`{"type":"assistant","parent_tool_use_id":%q,"message":{"id":%q,"model":"claude-opus-5-6","content":[],"usage":{"input_tokens":2,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d,"output_tokens":100,"cache_creation":{"ephemeral_1h_input_tokens":%d}}}}`,
			parent, id, read, written, written) + "\n"
	}
	work := map[string]*Attempt{}
	for name, out := range map[string]string{
		"cold": answer("m1", "", 0, 30_000) + answer("m2", "", 30_000, 500) + answer("m3", "s", 0, 9000),
		"warm": answer("m1", "", 20_000, 10_000) + answer("m2", "", 30_000, 500) + answer("m3", "s", 9000, 0),
		"more": answer("m1", "", 20_000, 10_000) + answer("m2", "", 30_000, 5000) + answer("m3", "s", 9000, 0),
	} {
		work[name], err = Read(strings.NewReader(begin+out), &Expect{Skill: "harbor", With: true, Model: "claude-opus-5-6"})
		require.NoError(t, err)
	}
	assert.Greater(t, work["cold"].Dollars, 1.5*work["warm"].Dollars)
	assert.InDelta(t, work["warm"].Work, work["cold"].Work, 1e-9)
	assert.Greater(t, work["more"].Work, 1.5*work["warm"].Work)
	assert.Positive(t, work["warm"].Work)
	got, err = Read(strings.NewReader(begin+strings.ReplaceAll(answer("m1", "", 1, 1), "opus-5-6", "none")), &Expect{Skill: "harbor", With: true, Model: "claude-opus-5-6"})
	require.NoError(t, err)
	assert.Zero(t, got.Work, "nobody knows the price")
	assert.True(t, isModel("claude-haiku-5-5", "claude-haiku-5-5-20261001"))
	assert.False(t, isModel("claude-opus-5", "claude-opus-5-6"), "a longer name is another model")
}

// TestStart runs a shell script in the place of Claude Code.
func TestStart(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no shell")
	}
	home := newHome(t)
	t.Setenv("HOME", home)
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "short")
	t.Setenv("SHOP_PASSWORD", "never for a run")
	person, err := ReadPerson(os.Environ(), home)
	require.NoError(t, err)
	n, onlyOpening := 0, 0
	start := func(ctx context.Context, script string) (*Job, *Attempt, error) {
		n++
		name := string(rune('a' + n))
		put(t, home, name+"/claude", "#!/bin/sh\n"+script)
		claude := filepath.Join(home, name, "claude")
		require.NoError(t, os.Chmod(claude, 0o700)) //nolint:gosec // G302: a program.
		run := filepath.Join(home, name, "run")
		require.NoError(t, os.MkdirAll(run, 0o700))
		job := &Job{
			Claude: claude, Model: "claude-opus-5-6", Prompt: "--say hello", Lock: &Lock{Run: run, Home: home, Person: person},
			Out: filepath.Join(home, name, "out"), MaxTurns: 9, Limit: time.Second, OnlyOpening: onlyOpening,
			Expect: Expect{Skill: "harbor", With: true, Model: "claude-opus-5-6"},
		}
		got, err := job.Start(ctx)
		return job, got, err
	}
	out := func(text string) string { return "cat <<'END'\n" + text + "END\n" }

	job, got, err := start(t.Context(), `printf '%s\n' "$@" > args; env > variables; pwd > place`+"\n"+out(begin+says+ready))
	require.NoError(t, err)
	assert.Equal(t, EndDone, got.End)
	assert.Empty(t, got.Broken)
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(job.Lock.Run, name))
		require.NoError(t, err)
		return string(data)
	}
	args := strings.Split(strings.TrimSpace(read("args")), "\n")
	assert.Equal(t, []string{"--", "--say hello"}, args[len(args)-2:], "a prompt is never an option")
	assert.Subset(t, args, []string{"dontAsk", "--strict-mcp-config", filepath.Join(job.Out, "settings.json")})
	assert.False(t, slices.ContainsFunc(args, func(arg string) bool { return strings.Contains(arg, "bypass") }))
	assert.Equal(t, job.Lock.Run+"\n", read("place"))
	assert.Contains(t, read("variables"), "ANTHROPIC_AUTH_TOKEN=short", "Claude Code needs it")
	assert.NotContains(t, read("variables"), "SHOP_PASSWORD")
	_, temp, _ := strings.Cut(read("variables"), "CLAUDE_CODE_TMPDIR=")
	temp, _, _ = strings.Cut(temp, "\n")
	assert.Regexp(t, `^(/private)?/tmp/c-\d+$`, temp)
	assert.NoDirExists(t, temp)

	job, got, err = start(t.Context(), out(begin+call("Bash", `{"command":"env"}`, "ANTHROPIC_AUTH_TOKEN=short", false)+ready))
	require.NoError(t, err)
	assert.Equal(t, SawSecret, got.Broken)
	saved, err := os.ReadFile(filepath.Join(job.Out, "out.jsonl"))
	require.NoError(t, err)
	assert.Contains(t, string(saved), "ANTHROPIC_AUTH_TOKEN=[hidden]")

	job, got, err = start(t.Context(), out(begin+says)+"sleep 60 & echo $! > child; sleep 60\n")
	require.NoError(t, err)
	child, err := strconv.Atoi(strings.TrimSpace(read("child")))
	require.NoError(t, err)
	assert.Eventually(t, func() bool { return exec.Command("kill", "-0", strconv.Itoa(child)).Run() != nil }, 5*time.Second, 50*time.Millisecond,
		"what the agent started is stopped too")
	assert.Equal(t, EndTime, got.End, "too slow is a result")
	assert.Empty(t, got.Broken)
	assert.Less(t, got.Took, 20*time.Second)

	onlyOpening = 3
	begun := func(id, tool string) string {
		return fmt.Sprintf(`{"type":"assistant","message":{"id":"m1","model":"claude-opus-5-6","content":[{"type":"tool_use","id":%q,"name":%q,"input":{"skill":"harbor"}}]}}`, id, tool) + "\n"
	}
	answered := func(id string) string {
		return fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":%q,"content":"x"}]}}`, id) + "\n"
	}
	opens, looks := call("Skill", `{"skill":"harbor"}`, "Launching skill", false), call("Read", `{"file_path":"/r/a.md"}`, "x", false)
	for _, test := range []struct {
		name, out string
		opened    bool
		end       End
	}{
		{"opened", looks + opens, true, EndLooked},
		{"too late", looks + looks + looks + opens, false, EndLooked},
		{"after a change", call("Write", `{"file_path":"/r/b.md"}`, "x", false) + opens, false, EndLooked},
		{"another skill", call("Skill", `{"skill":"tide"}`, "Launching skill", false) + looks + looks, false, EndLooked},
		{"done before", looks + ready, false, EndDone},
		{"beside other calls", begun("a", "Bash") + begun("t1", "Skill") + begun("b", "Write") + begun("c", "Read") + answered("a") + answered("t1"), true, EndLooked},
		{"a plan first", call("TaskCreate", "{}", "x", false) + call("ToolSearch", "{}", "x", false) + looks + opens, true, EndLooked},
		{"a refused command", call("Bash", "{}", "This command requires approval", true) + opens, true, EndLooked},
	} {
		after := "sleep 60\n"
		if test.end == EndDone {
			after = ""
		}
		_, got, err = start(t.Context(), out(begin+test.out)+after)
		require.NoError(t, err)
		assert.Equal(t, test.opened, got.Opened, test.name)
		assert.Equal(t, test.end, got.End, test.name)
		assert.Empty(t, got.Broken, test.name)
		assert.Less(t, got.Took, time.Second, test.name)
		if test.name == "another skill" {
			assert.Equal(t, []string{"tide"}, got.Others)
		}
	}
	onlyOpening = 0
	_, got, err = start(t.Context(), out(begin+says+`{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","isUsingOverage":true}}`+"\n"+ready))
	require.NoError(t, err)
	assert.Equal(t, Failed, got.Broken, "more would cost money")
	assert.NotEmpty(t, got.Limit)

	_, got, err = start(t.Context(), "echo 'Not logged in' >&2; exit 1\n")
	require.NoError(t, err)
	assert.Equal(t, Failed, got.Broken)
	assert.Equal(t, "Not logged in", got.Why)

	ctx, stop := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer stop()
	_, _, err = start(ctx, "sleep 60\n")
	require.ErrorIs(t, err, context.DeadlineExceeded, "the person stopped it")

	inCopy := *job
	inCopy.Out = filepath.Join(job.Lock.Run, "out")
	_, err = inCopy.Start(t.Context())
	require.ErrorIs(t, err, ErrLock, "the agent could read its own output")
	noLines := *job
	noLines.Out, noLines.Expect.With = filepath.Join(home, "no-lines"), false
	_, err = noLines.Start(t.Context())
	require.ErrorIs(t, err, ErrLock, "nothing would show that the skill leaked")
	for _, name := range []string{"CLAUDE.local.md", ".claude/x", ".git/x"} {
		put(t, home, string(rune('a'+n+1))+"/"+name, "Another project.")
		_, _, err = start(t.Context(), out(begin+ready))
		require.ErrorIs(t, err, ErrLock, name)
	}

	put(t, home, "CLAUDE.md", "That of the person is for every project.")
	_, _, err = start(t.Context(), out(begin+ready))
	require.NoError(t, err)
	put(t, job.Lock.Home, string(rune('a'+n+1))+"/CLAUDE.md", "Another project.")
	_, _, err = start(t.Context(), out(begin+ready))
	require.ErrorIs(t, err, ErrLock)
	put(t, job.Lock.Home, string(rune('a'+n+1))+"/run/.claude/settings.json", `{"sandbox": {"excludedCommands": ["git *"]}}`)
	_, _, err = start(t.Context(), out(begin+ready))
	require.ErrorIs(t, err, ErrLock, "the project opens the lock")
}

func TestRead_Limit(t *testing.T) {
	info := func(fields string) string {
		return `{"type":"rate_limit_event","rate_limit_info":{` + fields + `,"rateLimitType":"seven_day"}}` + "\n"
	}
	retry := func(status int) string {
		return fmt.Sprintf(`{"type":"system","subtype":"api_retry","error_status":%d}`, status) + "\n"
	}
	failed := func(why string) string {
		return fmt.Sprintf(`{"type":"result","subtype":"success","is_error":true,"result":%q}`, why)
	}
	for _, test := range []struct{ name, out, want string }{
		{"far", info(`"status":"allowed","utilization":0.3`), ""},
		{"a warning long before", info(`"status":"allowed_warning","utilization":0.76`), ""},
		{"near", info(`"status":"allowed_warning","utilization":0.92`), "the seven day limit is nearly used up"},
		{"near, without a number", info(`"status":"allowed_warning"`), "the seven day limit is nearly used up"},
		{"reached", info(`"status":"allowed_warning"`) + info(`"status":"rejected"`), "the seven day limit is used up"},
		{"it would cost money", info(`"status":"allowed","isUsingOverage":true`), "the seven day limit is used up, and more costs money"},
		{"a retry", retry(429), "the API took no more requests"},
		{"a retry for another reason", retry(529), ""},
		{"another limit is near", info(`"status":"allowed_warning","utilization":0.76,"unifiedWindows":{"five_hour":{"utilization":0.76},"seven_day":{"utilization":0.95}}`), "the seven day limit is nearly used up"},
		{"no more use for a long text", failed("Extra usage is required for long context"), "Extra usage is required for long context"},
		{"the words", failed("You've hit your session limit"), "You've hit your session limit"},
		{"other words", failed("API Error: 500"), ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := Read(strings.NewReader(test.out), &Expect{Skill: "harbor", With: true})
			require.NoError(t, err)
			assert.Equal(t, test.want, got.Limit)
			assert.Equal(t, strings.Contains(test.out, "rate_limit_info"), got.KnowsLimit)
		})
	}
}

// The program is for macOS, where TestRealClaude uses it. The mktemp of this system stands for the real one.
func TestMktemp(t *testing.T) {
	if _, err := os.Stat("/usr/bin/mktemp"); err != nil {
		t.Skip("no mktemp")
	}
	temp, here := t.TempDir(), t.TempDir()
	program := filepath.Join(t.TempDir(), "mktemp")
	require.NoError(t, os.WriteFile(program, mktemp, 0o700)) //nolint:gosec // G306: a program.
	for _, test := range []struct {
		args, want string
		isFolder   bool
	}{
		{"", temp + "/tmp.", false},
		{"-d", temp + "/tmp.", true},
		{"-t ships", temp + "/ships.", false},
		{"-dt ships", temp + "/ships.", true},
		{"-d -q -t ships", temp + "/ships.", true},
		{here + "/a.XXXXXX", here + "/a.", false},
		{"-d " + here + "/a.XXXXXX", here + "/a.", true},
		{"-p " + here, here + "/tmp.", false},
	} {
		cmd := exec.Command(program, strings.Fields(test.args)...) //nolint:gosec // G204: written above.
		cmd.Env = append(os.Environ(), "TMPDIR="+temp)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s: %s", test.args, out)
		name := strings.TrimSpace(string(out))
		assert.True(t, strings.HasPrefix(name, test.want), "%s: %s", test.args, name)
		info, err := os.Stat(name)
		require.NoError(t, err)
		assert.Equal(t, test.isFolder, info.IsDir(), test.args)
	}
	bin := filepath.Join(temp, "bin")
	require.NoError(t, os.Mkdir(bin, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "mktemp"), mktemp, 0o700)) //nolint:gosec // G306: a program.
	cmd := exec.Command(filepath.Join(bin, "mktemp"))                             //nolint:gosec // G204: written above.
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, temp, filepath.Dir(filepath.Clean(strings.TrimSpace(string(out)))), "without TMPDIR it is the folder of the run too")
}

// A rule for the pages of a host opens it for commands too, so the lock closes it: that of the person and of the project.
func TestSettings_Pages(t *testing.T) {
	home := newHome(t)
	run := filepath.Join(home, "runs", "1")
	put(t, home, ".claude/settings.json", `{"permissions": {"allow": ["WebFetch", "WebFetch(domain:docs.example.com)", "Bash(make *)"]}}`)
	put(t, run, ".claude/settings.json", `{"permissions": {"allow": ["WebFetch(domain:*.example.org)"]}}`)
	person, err := ReadPerson(nil, home)
	require.NoError(t, err)
	lock := &Lock{Run: run, Home: home, Person: person}
	require.NoError(t, lock.Check())
	data, err := lock.Settings("/tmp/c-1")
	require.NoError(t, err)
	var settings struct {
		Sandbox struct {
			Network struct{ DeniedDomains []string }
		}
	}
	require.NoError(t, json.Unmarshal(data, &settings))
	assert.Equal(t, []string{"docs.example.com", "*.example.org"}, settings.Sandbox.Network.DeniedDomains)
}

// TestIgnored has each place in which Git finds rules, for a project in a folder of a worktree.
func TestIgnored(t *testing.T) {
	main := filepath.Join(realDir(t), "main")
	put(t, main, ".gitignore", "/apps/web/dist\n*.top\n")
	put(t, main, "apps/.gitignore", "*.middle\n")
	put(t, main, "apps/web/.gitignore", "*.own\n!keep.top\n")
	put(t, main, "apps/web/deep/.gitignore", "*.deep\n")
	require.NoError(t, commit(t.Context(), main))
	put(t, main, ".git/info/exclude", "*.here\n!keep.general\n")
	general := filepath.Join(realDir(t), "general")
	require.NoError(t, os.WriteFile(general, []byte("*.general\n"), 0o600))
	gitIn(t, main, "config", "core.excludesFile", general)
	tree := filepath.Join(realDir(t), "tree")
	gitIn(t, main, "worktree", "add", "-q", tree)

	project, rules := filepath.Join(tree, "apps", "web"), filepath.Join(realDir(t), "rules")
	require.NoError(t, SaveRules(t.Context(), project, project, rules))
	require.NoError(t, os.RemoveAll(tree), "the rules need nothing of the project")
	require.NoError(t, os.Remove(general))
	ignored := []string{"dist/app.js", "a.top", "a.middle", "a.own", "deep/a.deep", "a.here", "a.general", "deep/:(top) é*.own"}
	others := []string{"src/dist/a.js", "keep.top", "a.deep", "keep.general", "../b.md", ":(top)a.md", "a\nb.md", "dist.md"}
	is, err := Ignored(t.Context(), rules, append(slices.Clone(ignored), others...))
	require.NoError(t, err)
	assert.ElementsMatch(t, ignored, slices.Collect(maps.Keys(is)))
}
