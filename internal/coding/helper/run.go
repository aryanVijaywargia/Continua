package helper

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/coding/skilltest"
)

const (
	// model is enough for a small change of a text, and uses less of a limit than the largest one.
	model    = "sonnet"
	maxTurns = "80"
	maxTime  = 15 * time.Minute
	// maxDollars stops a run that can cost money.
	maxDollars = 5
)

// tools are all that a run has.
var tools = []string{"Edit", "Glob", "Grep", "Read", "Write"}

// secret are files that a project can have beside its code, as patterns for the rules: those of skilltest.IsSecret.
// The config of Git can have a token in an address. The rules for private places of the user come on top.
var secret = func() []string {
	names := append(make([]string, 0, 80),
		".git/**", ".env", ".env.*", ".envrc", ".envrc.*", "*.env", "*.env.local", ".envs/**", ".aws/**", ".kube/**", ".docker/config.json",
		"*.pem", "*.key", "*.p12", "*.pfx", "*.keystore", "*.jks", "*.kdbx", "*.tfvars", "*.tfstate", "*.tfstate.backup",
		"id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*", "kubeconfig*", ".netrc", "_netrc", ".npmrc", "npmrc", ".pypirc", ".pgpass", ".condarc",
		"pip.conf", "pip.ini", ".git-credentials", ".htpasswd", "htpasswd", "auth.json", "token.json", "tokens.json", "settings.local.json", ".mcp.json",
	)
	for _, about := range []string{"credential", "secret", "service-account", "service_account", "serviceaccount"} {
		for _, kind := range []string{"json", "yml", "yaml", "toml", "ini", "txt"} {
			names = append(names, "*"+about+"*."+kind)
		}
	}
	return names
}()

// Task is one piece of work.
type Task struct {
	// Folder is where the agent works, the only place where it can write.
	Folder string
	// Read are folders that it can read too, such as those of projects.
	Read []string
	// Closed are folders of which it can read nothing but Folder. Of one with a folder of Read in it, only the files of
	// Continua are closed.
	Closed []string
	Prompt string
}

// Problem is an error whose text is for the user.
type Problem string

func (p Problem) Error() string { return string(p) }

// Quoted is a Problem with the words of the program, which can have anything in them.
type Quoted struct {
	Problem Problem
	Words   string
}

func (q *Quoted) Error() string { return string(q.Problem) + " It says: " + q.Words }

func (q *Quoted) Unwrap() error { return q.Problem }

func quote(problem Problem, words string) error {
	if words == "" {
		return problem
	}
	return &Quoted{problem, words}
}

// ErrNotReady reports that there is no agent that can work.
var ErrNotReady = errors.New("the agent is not ready")

// ErrWriteRefused reports that Claude Code refused a file in the folder of the task. The agent can still have written
// it later, so it comes with the last words.
var ErrWriteRefused = errors.New("Claude Code refused to write in the folder of the task")

// Run lets the agent do the task, and returns its last words. It returns a Problem when the agent could not do it.
func (c *Claude) Run(ctx context.Context, task *Task) (says string, err error) {
	status, err := c.Status(ctx)
	if err != nil {
		return "", err
	}
	if status.State != Ready {
		return "", ErrNotReady
	}
	defer func() {
		if err != nil {
			c.Forget() // The user can have signed out.
		}
	}()
	person, err := c.settings()
	if err != nil {
		return "", err
	}
	key := ""
	if status.KeySource == KeyOfContinua {
		if key, err = c.key(ctx); err != nil {
			return "", err
		}
	}
	rules, err := c.rules(task, person)
	if err != nil {
		return "", err
	}
	args := []string{
		"--print", "--model", model, "--output-format", "stream-json", "--verbose", "--permission-mode", "dontAsk",
		"--setting-sources", "project", // The folder has none, so this is without the settings of the user.
		"--strict-mcp-config", "--tools", strings.Join(tools, ","), "--settings", rules, "--no-session-persistence", "--max-turns", maxTurns,
	}
	if limit := status.Limit(); limit > 0 { // A cloud or a gateway can cost money too.
		args = append(args, "--max-budget-usd", strconv.Itoa(limit))
	}
	for _, folder := range task.Read {
		args = append(args, "--add-dir", folder)
	}
	program := c.program()
	limited, stop := context.WithTimeout(ctx, maxTime)
	defer stop()
	running, enough := context.WithCancel(limited)
	defer enough()
	read := &reading{stop: enough, isOnPlan: status.Pays == PaysPlan}
	var said bytes.Buffer
	cmd := exec.CommandContext(running, program, args...) //nolint:gosec // G204: the person's own Claude Code, without a shell.
	cmd.Dir, cmd.Env = task.Folder, environmentOf(os.Environ(), program, person, key)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(task.Prompt), read, &limitedWriter{to: &said, left: 64 << 10}
	skilltest.StopWithChildren(cmd)
	runErr := cmd.Run()
	skilltest.StopRest(cmd)
	read.flush()
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case read.problem != "":
		return "", quote(read.problem, read.words)
	case limited.Err() != nil:
		return "", Problem(fmt.Sprintf("The agent was not done after %d minutes, so Continua stopped it.", int(maxTime.Minutes())))
	case !read.hasResult:
		return "", quote("Claude Code stopped without a result.", lastLine(said.String(), runErr))
	}
	if slices.ContainsFunc(read.refused, func(path string) bool { return isIn(task.Folder, path) }) {
		return read.says, ErrWriteRefused
	}
	return read.says, nil
}

// rules are the settings of the run, as JSON. The mode dontAsk refuses all that they do not allow.
func (c *Claude) rules(task *Task, person *settings) (string, error) {
	for _, folder := range append([]string{task.Folder}, task.Read...) {
		if !skilltest.CanBeRule(folder) {
			return "", Problem(fmt.Sprintf("The folder %q has a sign in its name that the rules of Claude Code can't have.", folder))
		}
	}
	// A rule for a path from the root of the computer starts with two slashes.
	allow := []string{"Read(/" + task.Folder + "/**)", "Edit(/" + task.Folder + "/**)"}
	deny := []string{"WebFetch", "WebSearch", "Bash", "Agent", "Task"}
	for _, folder := range task.Read {
		allow = append(allow, "Read(/"+folder+"/**)")
		closed := []string{folder}
		if isIn(folder, task.Folder) { // A no for all of it would win against the yes for the folder of the task.
			closed = beside(folder, task.Folder)
		}
		for _, path := range closed {
			deny = append(deny, "Edit(/"+path+")", "Edit(/"+path+"/**)")
		}
	}
	// Once for all folders: with a list for each, many projects are too long for the start of a program.
	for _, name := range secret {
		deny = append(deny, "Read(//**/"+name+")")
	}
	private := skilltest.Private(c.home(), c.places.ClaudeFolder)
	for _, path := range task.Closed {
		hasOpen := slices.ContainsFunc(task.Read, func(folder string) bool { return isIn(path, folder) })
		switch {
		case !skilltest.CanBeRule(path):
		case hasOpen: // The data of Continua can stand beside a project.
			deny = append(deny, "Read(/"+path+"/*.db*)", "Read(/"+path+"/mcp-servers.json)")
		case !slices.Contains(private, path):
			private = append(private, path)
		}
	}
	for _, path := range private {
		closed := []string{path}
		if isIn(path, task.Folder) {
			closed = beside(path, task.Folder)
		}
		for _, path := range closed {
			deny = append(deny, "Read(/"+path+")", "Read(/"+path+"/**)")
		}
	}
	rules := map[string]any{
		"disableAllHooks":     true,
		"crossSessionInbound": "refuse",
		"permissions": map[string]any{
			"allow": allow, "deny": deny, "disableAutoMode": "disable", "disableBypassPermissionsMode": "disable",
			"blockReadsOutsideWorkingDirectories": true, "blockWritesOutsideWorkingDirectories": true,
		},
	}
	if person.APIKeyHelper != "" {
		rules["apiKeyHelper"] = person.APIKeyHelper
	}
	data, err := json.Marshal(rules)
	return string(data), err
}

// beside are all files and folders in a private folder but the way to the folder of the run.
func beside(private, folder string) (paths []string) {
	for isIn(private, folder) && folder != private {
		parent := filepath.Dir(folder)
		entries, _ := os.ReadDir(parent) // What the server can't read, its agent can't read either.
		for _, entry := range entries {
			if path := filepath.Join(parent, entry.Name()); path != folder && skilltest.CanBeRule(path) {
				paths = append(paths, path)
			}
		}
		folder = parent
	}
	return paths
}

// isIn says if path is the folder or in it.
func isIn(folder, path string) bool {
	rel, err := filepath.Rel(folder, path)
	return err == nil && filepath.IsLocal(rel)
}

// reading reads the lines of --output-format stream-json while the program runs.
type reading struct {
	line      []byte
	stop      func()
	isOnPlan  bool
	hasResult bool
	says      string
	problem   Problem
	// words are what the program says about the problem.
	words string
	// refused are the files that the agent wanted to write and could not.
	refused []string
}

const maxLine = 32 << 20

func (r *reading) Write(data []byte) (int, error) {
	for rest := data; len(rest) > 0; {
		at := bytes.IndexByte(rest, '\n')
		if at < 0 {
			if len(r.line)+len(rest) > maxLine {
				return 0, bufio.ErrTooLong
			}
			r.line = append(r.line, rest...)
			break
		}
		r.add(append(r.line, rest[:at]...))
		r.line, rest = r.line[:0], rest[at+1:]
	}
	return len(data), nil
}

func (r *reading) flush() {
	r.add(r.line)
	r.line = nil
}

// add reads one event.
func (r *reading) add(line []byte) {
	var e struct {
		Type       string            `json:"type"`
		Subtype    string            `json:"subtype"`
		Mode       string            `json:"permissionMode"`
		Tools      []string          `json:"tools"`
		MCPServers []json.RawMessage `json:"mcp_servers"`
		IsError    bool              `json:"is_error"`
		Result     string            `json:"result"`
		Plan       struct {
			IsOverage bool `json:"isUsingOverage"`
		} `json:"rate_limit_info"`
		Denials []struct {
			Tool  string `json:"tool_name"`
			Input struct {
				File string `json:"file_path"`
			} `json:"tool_input"`
		} `json:"permission_denials"`
	}
	if json.Unmarshal(line, &e) != nil || r.problem != "" {
		return
	}
	switch {
	case e.Type == "system" && e.Subtype == "init":
		isOther := func(tool string) bool { return !slices.Contains(tools, tool) }
		if e.Mode != "dontAsk" || len(e.MCPServers) > 0 || slices.ContainsFunc(e.Tools, isOther) {
			r.fail("Claude Code started with more rights than it needs for this, so Continua stopped it. An update of Claude Code can help.")
		}
	case e.Type == "rate_limit_event" && r.isOnPlan && e.Plan.IsOverage:
		r.fail("The limit of your plan is used up, and more would cost money, so Continua stopped the agent.")
	case e.Type == "result":
		r.hasResult, r.says = true, strings.TrimSpace(e.Result)
		for _, denied := range e.Denials {
			if denied.Tool == "Write" || denied.Tool == "Edit" {
				r.refused = append(r.refused, denied.Input.File)
			}
		}
		switch {
		case e.Subtype == "error_max_turns":
			r.fail("The agent needed too many steps, so Continua stopped it. Try it with less at once.")
		case e.Subtype == "error_max_budget_usd":
			r.fail(Problem(fmt.Sprintf("The agent used $%d, counted at API prices, so Continua stopped it. Try it with less at once.", maxDollars)))
		case e.Subtype != "success" || e.IsError: // An error of the API comes as "success" with is_error.
			r.words = short(orElse(r.says, e.Subtype))
			r.fail("Claude Code stopped with an error.")
		}
	}
}

func (r *reading) fail(problem Problem) {
	r.problem = problem
	r.stop()
}

func orElse(text, other string) string {
	if text == "" {
		return other
	}
	return text
}

func short(text string) string {
	const most = 500
	if letters := []rune(text); len(letters) > most {
		return string(letters[:most]) + "…"
	}
	return text
}

func lastLine(text string, err error) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	last := lines[len(lines)-1]
	if last == "" && err != nil {
		last = err.Error()
	}
	return short(last)
}

// limitedWriter keeps the start of what a program says.
type limitedWriter struct {
	to   io.Writer
	left int
}

func (w *limitedWriter) Write(data []byte) (int, error) {
	part := data[:min(len(data), w.left)]
	w.left -= len(part)
	_, err := w.to.Write(part)
	return len(data), err
}
