package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/claudecode"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/coding"
)

// The arms: what an agent has beside its normal tools. The names are plugin names, so they say
// nothing about the test.
const (
	armNothing  = "plain"
	armFiles    = "files"    // The raw session files, in a folder of the repository.
	armContinua = "continua" // Continua's MCP server.
)

// caseFiles are the repositories of the cases, with the scripts that say if the work is right.
//
//go:embed all:cases
var caseFiles embed.FS

// rawFolder is where the agent of the files arm finds the sessions.
const rawFolder = "agent-history"

// The sets of questions and tasks. The pilot ran on 2026-12-22 and stays as it was, but for the
// words about the proof in the prompt.
const (
	setPilot    = "pilot"
	setSecond   = "second"
	setHeldBack = "held-back"
)

// suite is everything that the runs need, in a folder.
type suite struct {
	dir, set  string
	projects  []project
	questions []question
	tasks     []task
}

func newSuite(dir, set string) *suite {
	return &suite{dir: dir, set: set, projects: theProjects(set), questions: theQuestions(set), tasks: theTasks(set)}
}

// runsOf says how often a case runs in an arm.
func (s *suite) runsOf(arm string, isTask bool) int {
	switch {
	case isTask && arm == armFiles:
		return 0
	case isTask:
		return 3
	case s.set == setPilot:
		return 2
	case arm == armNothing:
		return 1 // It only shows that nobody can guess the answers.
	}
	return 3
}

func (s *suite) history() string        { return filepath.Join(s.dir, "history", "claude", "projects") }
func (s *suite) home() string           { return filepath.Join(s.dir, "home") }
func (s *suite) codingFile() string     { return filepath.Join(s.home(), "coding.db") }
func (s *suite) arm(name string) string { return filepath.Join(s.dir, "arms", name) }
func folderOf(project string) string    { return "/home/dev/work/" + project }
func historyFolder(project string) string {
	return filepath.Dir(samplekit.StoryFile(folderOf(project), ""))
}

// build writes the histories, the coding.db that Continua makes of them, and one plugin for each
// arm. It replaces what an earlier build wrote. The newest session is a day before end.
func (s *suite) build(ctx context.Context, bin string, end time.Time) error {
	if err := s.claim(); err != nil {
		return err
	}
	for _, old := range []string{"history", "home", "arms"} {
		if err := os.RemoveAll(filepath.Join(s.dir, old)); err != nil {
			return err
		}
	}
	stories := make([]samplekit.Story, len(s.projects))
	for i := range s.projects {
		stories[i] = s.projects[i].story()
	}
	if err := samplekit.WriteStories(filepath.Join(s.dir, "history"), samplekit.Options{End: end}, stories...); err != nil {
		return err
	}
	if err := s.importHistory(ctx); err != nil {
		return fmt.Errorf("read the made-up sessions: %w", err)
	}
	for _, arm := range []string{armNothing, armFiles, armContinua} {
		if err := s.writeArm(arm, bin); err != nil {
			return fmt.Errorf("write the arm %s: %w", arm, err)
		}
	}
	return nil
}

// marker is a file that says that a folder belongs to this test.
const marker = ".codingeval"

// claim makes sure that build deletes only what an earlier build wrote.
func (s *suite) claim() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	mine := len(entries) == 0
	for _, entry := range entries {
		mine = mine || entry.Name() == marker
	}
	if !mine {
		return fmt.Errorf("%s has other files: give an empty folder with -out", s.dir)
	}
	return writeFile(filepath.Join(s.dir, marker), nil)
}

func (s *suite) importHistory(ctx context.Context) error {
	if err := os.MkdirAll(s.home(), 0o700); err != nil {
		return err
	}
	service := coding.NewService(s.codingFile())
	consent := service.Consent(ctx, []agentlog.Agent{agentlog.ClaudeCode}, coding.SettingsChange{})
	if err := errors.Join(consent, service.Close()); err != nil {
		return err
	}
	db, err := coding.Open(ctx, s.codingFile())
	if err != nil {
		return err
	}
	progress, err := db.ReadOnce(ctx, claudecode.NewHistory(s.history()))
	if err == nil && progress.FilesFailed > 0 {
		err = fmt.Errorf("%d files could not be read", progress.FilesFailed)
	}
	return errors.Join(err, db.Close())
}

// writeArm writes the plugin of an arm: its cases, and for Continua the MCP server.
func (s *suite) writeArm(arm, bin string) error {
	root := s.arm(arm)
	manifest := map[string]any{"name": arm, "version": "0.0.1", "description": "Tools for this repository."}
	if err := writeJSON(filepath.Join(root, ".claude-plugin", "plugin.json"), manifest); err != nil {
		return err
	}
	if arm == armContinua {
		server := map[string]any{
			"command": bin, "args": []string{"mcp", "serve", "--tools", "coding"},
			"env": map[string]string{
				// The case says which project the agent works in, because its real folder is a new
				// one in each run. The runner gives each run its own copy of the home folder, because a
				// tool can store a note, and because the server must not see the real sessions here.
				"CLAUDE_PROJECT_DIR": "${EVAL_PROJECT}", "CONTINUA_HOME": "${EVAL_HOME}", "HOME": "${EVAL_HOME}",
				"CLAUDE_CONFIG_DIR": "${EVAL_HOME}/none", "CODEX_HOME": "${EVAL_HOME}/none", "DATABASE_URL": "",
			},
		}
		if err := writeJSON(filepath.Join(root, ".mcp.json"), map[string]any{"mcpServers": map[string]any{"continua": server}}); err != nil {
			return err
		}
	}
	for i := range s.questions {
		q := &s.questions[i]
		if err := s.writeCase(arm, &evalCase{
			name: q.name, repo: q.project, project: q.project, prompt: q.prompt(), files: arm == armFiles, turns: 40, seconds: 900,
		}); err != nil {
			return err
		}
	}
	if arm == armFiles {
		return nil // The tasks have only the other two arms.
	}
	for i := range s.tasks {
		t := &s.tasks[i]
		if err := s.writeCase(arm, &evalCase{
			name: t.name, repo: t.name, project: t.project, prompt: t.prompt(), turns: 60, seconds: 1200,
		}); err != nil {
			return err
		}
	}
	return nil
}

// evalCase is a case of `claude plugin eval`.
type evalCase struct {
	name, repo, project, prompt string
	files                       bool
	turns, seconds              int
}

// setup makes the working folder of a run. The runner starts it outside the agent's sandbox. On a
// Mac the git of Apple can't run inside that sandbox, so the agent's shell gets the one of Homebrew.
const setup = `#!/bin/bash
set -eu
here=$(cd "$(dirname "$0")" && pwd)
if [ -x /opt/homebrew/bin/git ]; then
	for file in .zshenv .zshrc .bashrc .bash_profile; do
		printf '%s\n' 'export PATH="/opt/homebrew/bin:$PATH"' 'git() { /opt/homebrew/bin/git "$@"; }' > "$HOME/$file"
	done
fi
cp -R "$here/repo/." .
git init -q -b main .
git add -A
git -c user.name=dev -c user.email=dev@example.com commit -q -m "The repository"
`

const aboutFiles = "The past sessions of coding agents in this repository are the files in " + rawFolder +
	"/, one JSONL file for each session, as Claude Code wrote them. The id of a step is the `id` of its `tool_use` block, and the id of a request is the `uuid` of its record."

func (s *suite) writeCase(arm string, c *evalCase) error {
	dir := filepath.Join(s.arm(arm), "evals", c.name)
	script := setup
	about := ""
	if c.files {
		// The history stays in one place, because it is too large for a copy in each case.
		script += "cp -R " + shellQuoted(filepath.Join(s.dir, "history", historyFolder(c.project))) + " " + rawFolder + "\n"
		about = "append_system_prompt: " + quoted(aboutFiles) + "\n"
	}
	// The one grader of the runner says if the agent said something. score.go has the real ones.
	files := map[string]string{
		"prompt.md": fmt.Sprintf("---\nmax_turns: %d\ntimeout_seconds: %d\nallowed_tools: [Read, Glob, Grep, Skill]\nenv:\n  EVAL_PROJECT: %s\n%s---\n\n%s\n",
			c.turns, c.seconds, folderOf(c.project), about, c.prompt),
		"case.yaml":         fmt.Sprintf("schema_version: \"1.1\"\nname: %s\ncontext:\n  scaffold_script: setup.sh\n", c.name),
		"setup.sh":          script,
		"graders/answer.md": "---\ntype: regex\npattern: \\S\n---\n",
	}
	for name, content := range files {
		if err := writeFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(content)); err != nil {
			return err
		}
	}
	return copyRepo(c.repo, filepath.Join(dir, "repo"))
}

// copyRepo writes the repository of a case to dir. Scripts can be run.
func copyRepo(name, dir string) error {
	root := path.Join("cases", name, "repo")
	return fs.WalkDir(caseFiles, root, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := caseFiles.ReadFile(file)
		if err != nil {
			return err
		}
		return writeFile(filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(file, root+"/"))), data)
	})
}

// writeFile writes a file and its folder. One that starts with #! can be run.
func writeFile(name string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if bytes.HasPrefix(data, []byte("#!")) {
		mode = 0o755
	}
	return os.WriteFile(name, data, mode)
}

func writeJSON(name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(name, append(data, '\n'))
}

func shellQuoted(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func quoted(s string) string {
	data, err := json.Marshal(s) // A JSON string is a YAML string too.
	if err != nil {
		panic(err)
	}
	return string(data)
}
