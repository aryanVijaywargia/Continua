package coding

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// DraftKind is a kind of Draft, as in the contract.
type DraftKind string

// The kinds.
const (
	SkillDraft DraftKind = "skill"
	EvalDraft  DraftKind = "eval"
)

// ErrTextMissing reports that a draft needs text that is hidden or deleted.
var ErrTextMissing = errors.New("coding: the text of the sessions is not stored")

// Draft is a skill or an eval made from a finding with a fixed template. Continua writes it
// into no folder and runs no eval.
type Draft struct {
	Kind DraftKind
	// Folder is where the files belong in the repository.
	Folder string
	Files  []DraftFile
}

// DraftFile is one file of a draft.
type DraftFile struct {
	Path, Text string
}

// fillIn stands for what the history does not say, so the user has to.
const fillIn = "FILL IN"

// Drafts returns what the user can make from the finding.
func (f *Finding) Drafts() []DraftKind {
	if f.Kind == FindingNotSeenAgain {
		return []DraftKind{EvalDraft} // It gives no advice.
	}
	return []DraftKind{SkillDraft, EvalDraft}
}

// Draft writes a skill or an eval from a finding, with the masked text of its cases.
func (db *DB) Draft(ctx context.Context, id string, kind DraftKind) (*Draft, error) {
	f, err := db.Finding(ctx, id)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(f.Drafts(), kind) {
		return nil, ErrNotFound
	}
	if f.DraftsOff != "" {
		return nil, ErrTextMissing
	}
	lesson := f.lesson()
	if kind == SkillDraft {
		return &Draft{
			Kind: kind, Folder: SkillFolder(f.Agent) + "/" + lesson.name,
			Files: []DraftFile{{Path: "SKILL.md", Text: lesson.skill()}},
		}, nil
	}
	i := slices.IndexFunc(f.cases, func(r *run) bool { return r.text != "" })
	newest := f.cases[i]
	prompt, err := db.promptOf(ctx, newest)
	if err != nil {
		return nil, err
	}
	// What the user asked for again and again is a task on its own. Another later request, such as "look
	// again", is none.
	if newest.request > 1 && (f.Repeated == nil || f.Repeated.Request == "") {
		first := *newest
		first.request = 1
		begin, err := db.promptOf(ctx, &first)
		if err != nil {
			return nil, err
		}
		prompt = fmt.Sprintf("%s\n\n%s: what was done until here, in place of this line. Then the user asked:\n\n%s", begin, fillIn, prompt)
	}
	return &Draft{Kind: kind, Folder: "evals/" + lesson.name, Files: lesson.eval(newest.session, prompt)}, nil
}

// Repetition is one time that the work of a finding came back.
type Repetition struct {
	// Request is what the user asked for.
	Request string
	// Commands are what the agent ran for it, with a note behind one that failed.
	Commands []string
}

// Repetitions returns the newest times of repeated work, with the masked text that is stored.
func (db *DB) Repetitions(ctx context.Context, f *Finding, limit int) (times []Repetition, err error) {
	const most, longest = 40, 1500
	for _, r := range f.cases {
		if len(times) == limit {
			break
		}
		if r.request == 0 || r.nearBlock {
			continue
		}
		request, err := db.promptOf(ctx, r)
		if err != nil {
			return nil, err
		}
		one := Repetition{Request: shorten(request, longest)}
		commands, err := db.q.ListCommandsOfRequest(ctx, codingsqlite.ListCommandsOfRequestParams{Source: r.source, Request: r.request, Most: most})
		if err != nil {
			return nil, fmt.Errorf("read the commands of a request: %w", err)
		}
		for _, command := range commands {
			text := shorten(command.Command, longest)
			if command.Failed == 1 {
				text += "  (this one failed)"
			}
			one.Commands = append(one.Commands, text)
		}
		times = append(times, one)
	}
	return times, nil
}

// SkillFolder is where the agent looks for the skills of a project.
func SkillFolder(agent agentlog.Agent) string {
	switch agent {
	case agentlog.ClaudeCode:
		return ".claude/skills"
	default: // All others read this one, too.
		return ".agents/skills"
	}
}

// promptOf reads the request that a case belongs to. For a case in a subagent that is the
// task that its parent wrote.
func (db *DB) promptOf(ctx context.Context, r *run) (string, error) {
	if r.request == 0 {
		return fillIn, nil
	}
	prompt, err := db.text(ctx, r.source, agentlog.Prompt, r.request)
	if err != nil {
		return "", err
	}
	return cmp.Or(strings.TrimSpace(prompt.Text), fillIn), nil
}

// lesson is what a finding says, in the parts that a skill and an eval need.
type lesson struct {
	name string
	// use says when the agent needs the skill, and what the skill does.
	use   string
	steps []string
	// check says how the agent sees that the skill did its work.
	check string
	// hint can help the user to write the test of the eval. It is one line, or "".
	hint string
}

// checkCommand returns the newest command that ran the check and that works on its own in this
// repository, or "". What ran after a refusal can be a way around it.
func (f *Finding) checkCommand() string {
	for _, r := range f.cases {
		if bare := shell.BareCheck(r.text); bare != "" && !r.nearBlock {
			return bare
		}
	}
	return ""
}

func (f *Finding) lesson() lesson {
	switch f.Kind {
	case FindingUnmarked:
		check, command, example := f.Unmarked.Check, f.checkCommand(), ""
		if command != "" {
			example = ", such as " + command
		}
		return lesson{
			name: "run-" + nameOf(check, "checks"),
			use:  "Use before you run tests, a build or lint in this repository" + example + ". Keeps a failed check visible.",
			steps: []string{
				"Start the command with `set -o pipefail`.",
				"Put no other command after it.",
				"Shorten the output only with `tail`, as in " + Code("set -o pipefail; "+cmp.Or(command, fillIn)+" 2>&1 | tail -20") + ".",
			},
			check: "A run that prints a failure also ends with an error. If it does not, run it again without the pipe.",
			hint:  "The check of this repository: " + check,
		}
	case FindingWorkedInstead:
		failed, worked := f.WorkedInstead.Failed, f.WorkedInstead.Worked
		return lesson{
			name:  nameOf(worked, "right-command"),
			use:   "Use when you need `" + failed + "` in this repository. Has the command that worked here.",
			steps: []string{"Run " + Code(worked) + ".", "Do not start with " + Code(failed) + ". It failed here."},
			check: "The command ends without an error.",
			hint:  f.hint,
		}
	case FindingRepeated:
		return f.repeatedLesson()
	default:
		return lesson{name: nameOf(f.NotSeenAgain.Command, "old-failure"), hint: f.hint}
	}
}

func (f *Finding) repeatedLesson() lesson {
	if f.Repeated.Request != "" {
		return lesson{
			name:  nameOf(f.Repeated.Request, "repeated-request"),
			use:   "Use when the user asks: " + oneLine(f.Repeated.Request),
			steps: []string{fillIn + ": the steps that led to a good result."},
			check: fillIn + ": how to see that the result is good.",
		}
	}
	l := lesson{
		name:  nameOf(f.Repeated.Commands[0], "repeated-work"),
		use:   fillIn + ": say when an agent needs these commands, for example at the start of a task.",
		check: "Each command ends without an error.",
	}
	for _, command := range f.Repeated.Commands {
		l.steps = append(l.steps, "Run "+Code(command)+".")
	}
	l.steps = append(l.steps, "If a command fails, stop and say which one.")
	return l
}

var (
	nameWord = regexp.MustCompile(`[a-z]+`)
	backtick = regexp.MustCompile("`+")
	tag      = regexp.MustCompile(`</?\w[^<>]*>`)
)

// nameOf makes a short name for a file from the words of a command.
func nameOf(command, fallback string) string {
	var words []string
	for _, word := range nameWord.FindAllString(strings.ToLower(command), -1) {
		if len(words) < 3 && !slices.Contains([]string{"filter", "node", "npm", "pnpm", "run"}, word) {
			words = append(words, word)
		}
	}
	return shortName(cmp.Or(strings.Join(words, "-"), fallback))
}

// shortName keeps a name in the 64 characters that a skill can have.
func shortName(name string) string { return strings.Trim(name[:min(60, len(name))], "-") }

// Code puts a command in backticks, more of them than the command has in a row.
func Code(command string) string {
	longest := 0
	for _, found := range backtick.FindAllString(command, -1) {
		longest = max(longest, len(found))
	}
	if longest == 0 {
		return "`" + command + "`"
	}
	fence := strings.Repeat("`", longest+1)
	return fence + " " + command + " " + fence
}

func (l *lesson) skill() string {
	var description bytes.Buffer // JSON is also YAML, whatever the text has in it.
	encoder := json.NewEncoder(&description)
	encoder.SetEscapeHTML(false)
	// A description of a skill cannot have a tag, and `cat <path>` looks like one.
	_ = encoder.Encode(tag.ReplaceAllString(l.use, "…")) // A string always encodes.
	var steps strings.Builder
	for i, step := range l.steps {
		fmt.Fprintf(&steps, "%d. %s\n", i+1, step)
	}
	title := strings.ReplaceAll(l.name, "-", " ")
	return fmt.Sprintf(`---
name: %s
description: %s
---

# %s%s

%s
## Check the result

%s
`, l.name, strings.TrimSpace(description.String()), strings.ToUpper(title[:1]), title[1:], steps.String(), l.check)
}

// eval returns a task folder of Harbor. Its task is the request that had the problem.
func (l *lesson) eval(session *Session, prompt string) []DraftFile {
	hint := ""
	if l.hint != "" {
		hint = "# " + oneLine(l.hint) + "\n"
	}
	return []DraftFile{
		{Path: "instruction.md", Text: prompt + "\n"},
		{Path: "task.toml", Text: `version = "1.0"

[metadata]
category = "` + l.name + `"

[agent]
timeout_sec = 1800.0

[verifier]
timeout_sec = 600.0

[environment]
build_timeout_sec = 600.0
cpus = 2
`},
		{Path: "environment/Dockerfile", Text: fmt.Sprintf(`# %[1]s: an image with the tools of %[2]s
FROM %[1]s

WORKDIR /app

# %[1]s: the address of the repository, and the commit before the task.
# The session was on the branch %[3]s. The history does not have the commit.
RUN git clone %[1]s . && git checkout %[1]s
`, fillIn, oneLine(session.Repository.Name), cmp.Or(oneLine(session.Branch), fillIn))},
		{Path: "tests/test.sh", Text: fmt.Sprintf(`#!/bin/bash
# %[1]s: a command that fails before the task is done and passes after it. Try both.
%[2]scd /app
if %[1]s; then
  echo 1 > /logs/verifier/reward.txt
else
  echo 0 > /logs/verifier/reward.txt
fi
`, fillIn, hint)},
	}
}
