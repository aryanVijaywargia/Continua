package claudecode

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

var mainFile = &agentlog.Source{Agent: agentlog.ClaudeCode, Key: "k", MainKey: "k", SessionID: "s"}

// line returns a record with these fields. The minute in its time is n, and so is its uuid.
func line(n int, kind, fields string) string {
	return fmt.Sprintf(`{"type":%q,"uuid":"u%d","timestamp":"2026-03-14T09:%02d:00.000Z","version":"2.1.0",%s}`, kind, n, n, fields)
}

func user(n int, text, fields string) string {
	return line(n, "user", fmt.Sprintf(`%s"message":{"role":"user","content":%q}`, fields, text))
}

func says(n int, text string) string {
	return line(n, "assistant", fmt.Sprintf(`"message":{"id":"m%d","model":"model","usage":{},"content":[{"type":"text","text":%q}]}`, n, text))
}

func calls(n int, tool, input string) string {
	return line(n, "assistant", fmt.Sprintf(
		`"message":{"id":"m%d","model":"model","usage":{},"content":[{"type":"tool_use","id":"t%d","name":%q,"input":%s}]}`, n, n, tool, input))
}

func result(n, call int, output string, isError bool, fields string) string {
	return line(n, "user", fmt.Sprintf(
		`%s"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t%d","content":%q,"is_error":%t}]}`, fields, call, output, isError))
}

func readLines(t *testing.T, source *agentlog.Source, lines ...string) *agentlog.Batch {
	t.Helper()
	r, err := newReader(source, "", nil)
	require.NoError(t, err)
	for _, l := range lines {
		r.Line([]byte(l))
	}
	batch, _, err := r.Batch()
	require.NoError(t, err)
	return batch
}

func textsOf(batch *agentlog.Batch, role agentlog.Role) []string {
	var texts []string
	for i := range batch.Texts {
		if batch.Texts[i].Role == role {
			texts = append(texts, batch.Texts[i].Text)
		}
	}
	return texts
}

func TestReader_Marks(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, output, fields string
		isError              bool
		want                 agentlog.Mark
	}{
		{name: "good", output: "done", want: agentlog.OK},
		{name: "an exit code", output: "Exit code 2\nno", isError: true, want: agentlog.Failed},
		{name: "refused, as a text", output: "The user doesn't want to proceed with this tool use.", isError: true, want: agentlog.Denied},
		{name: "not allowed yet", output: "This command requires approval", isError: true, want: agentlog.Denied},
		{name: "not granted yet", output: "Claude requested permissions to write to /a, but you haven't granted it yet.", isError: true, want: agentlog.Denied},
		{name: "refused, as a kind", output: "no", isError: true, fields: `"toolDenialKind":"permission-rule",`, want: agentlog.Denied},
		{name: "stopped, as a kind", output: "no", isError: true, fields: `"toolDenialKind":"interrupted",`, want: agentlog.Interrupted},
		{name: "stopped", output: "half", fields: `"toolUseResult":{"interrupted":true},`, want: agentlog.Interrupted},
		{name: "too slow", output: "Command timed out after 2m", isError: true, fields: `"toolUseResult":{"interrupted":true},`, want: agentlog.Failed},
		{name: "another call failed", output: "<tool_use_error>Cancelled: parallel tool call Bash(go test ./...) errored</tool_use_error>", isError: true, want: agentlog.Interrupted},
		{name: "another call failed, in an older version", output: "<tool_use_error>Sibling tool call errored</tool_use_error>", isError: true, want: agentlog.Interrupted},
		{name: "a hook", output: "PreToolUse:Bash hook error: [guard.sh]: no", isError: true, want: agentlog.HookBlocked},
		{name: "a hook, with a kind", output: "PreToolUse:Bash hook error: [guard.sh]: no", isError: true, fields: `"toolDenialKind":"permission-rule",`, want: agentlog.HookBlocked},
		{name: "an output that quotes a rule", output: "Permission to use Bash has been denied.", want: agentlog.OK},
		{name: "a result that is a list", output: "ok", fields: `"toolUseResult":[{"type":"text"}],`, want: agentlog.OK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			batch := readLines(t, mainFile, user(0, "go", ""), calls(1, "Bash", `{"command":"make"}`), result(2, 1, tt.output, tt.isError, tt.fields))
			assert.Equal(t, tt.want, batch.Steps[1].Mark)
			assert.Empty(t, batch.Unknowns)
		})
	}
	batch := readLines(t, mainFile, user(0, "go", ""), calls(1, "Bash", `{"command":"make"}`))
	assert.Equal(t, agentlog.NoResult, batch.Steps[1].Mark)
}

func TestReader_Prompts(t *testing.T) {
	t.Parallel()
	subagent := *mainFile
	subagent.Subagent = &agentlog.Subagent{ID: "a"}
	tests := []struct {
		name, line string
		source     *agentlog.Source
		// typed is "" when the line starts no request.
		typed string
	}{
		{name: "old", line: user(1, "do it", ""), typed: "true"},
		{name: "typed", line: user(1, "do it", `"origin":{"kind":"human"},"promptSource":"typed","turnOrigin":"human","entrypoint":"cli",`), typed: "true"},
		{name: "from a program", line: user(1, "do it", `"promptSource":"sdk","turnOrigin":"sdk","entrypoint":"sdk-py",`), typed: "false"},
		{name: "from a program, old", line: user(1, "do it", `"entrypoint":"sdk-cli",`), typed: "false"},
		{name: "from a schedule", line: user(1, "do it", `"turnOrigin":"scheduled",`), typed: "false"},
		{name: "from the parent agent", line: user(1, "do it", ""), source: &subagent, typed: "false"},
		{name: "a notification", line: user(1, "it ended", `"turnOrigin":"task_notification",`)},
		{name: "a note", line: user(1, "note", `"isMeta":true,`)},
		{name: "a skill", line: user(1, "skill text", `"sourceToolUseID":"t1",`)},
		{name: "a summary", line: user(1, "so far", `"isCompactSummary":true,`)},
		{name: "a stop", line: user(1, "[Request interrupted by user]", "")},
		{name: "a shell line of the user", line: user(1, "<bash-input>ls</bash-input>", "")},
		{name: "a subagent inside an old main file", line: user(1, "do it", `"isSidechain":true,`)},
		{name: "nothing", line: user(1, "  ", "")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			source := mainFile
			if tt.source != nil {
				source = tt.source
			}
			batch := readLines(t, source, tt.line)
			if tt.typed == "" {
				assert.Empty(t, batch.Requests)
				assert.Empty(t, batch.Texts)
				return
			}
			require.Len(t, batch.Requests, 1)
			assert.Equal(t, tt.typed == "true", batch.Requests[0].Typed)
			assert.Equal(t, []string{"do it"}, textsOf(batch, agentlog.Prompt))
		})
	}
}

// What the user ran, and what came before the summary that a file starts with, is in no step.
func TestReader_Elsewhere(t *testing.T) {
	t.Parallel()
	summary := func(n int) string { return user(n, "so far", `"isCompactSummary":true,`) }
	assert.Len(t, readLines(t, mainFile, summary(1), user(2, "do it", "")).Elsewhere, 1)
	assert.Empty(t, readLines(t, mainFile, user(1, "do it", ""), summary(2)).Elsewhere)
	ran := readLines(t, mainFile, user(1, "do it", ""), user(2, "<bash-input>go test ./...</bash-input>", ""), user(3, "<bash-stdout>ok</bash-stdout>", ""))
	require.Len(t, ran.Elsewhere, 1)
	assert.True(t, ran.Elsewhere[0].After(ran.Requests[0].Start))

	// A hook can run the tests after each edit, or at the end of a turn.
	hook := func(fields string) *agentlog.Batch {
		return readLines(t, mainFile, user(1, "do it", ""), `{"type":"attachment","uuid":"h","timestamp":"2026-05-01T10:00:05.000Z","attachment":{`+fields+`}}`)
	}
	assert.Len(t, hook(`"type":"hook_success","hookEvent":"PostToolUse","command":"go test ./...","stdout":"ok shop 0.1s"`).Elsewhere, 1)
	assert.Len(t, hook(`"type":"hook_additional_context","hookEvent":"PostToolUse","content":["All tests pass"]`).Elsewhere, 1)
	assert.Empty(t, hook(`"type":"hook_success","hookEvent":"PostToolUse","command":"gofmt -w cart.go"`).Elsewhere)
	assert.Empty(t, hook(`"type":"hook_success","hookEvent":"SessionStart","command":"./check-env.sh"`).Elsewhere)
	stop := readLines(t, mainFile, user(1, "do it", ""),
		`{"type":"system","subtype":"stop_hook_summary","uuid":"s","timestamp":"2026-05-01T10:00:05.000Z","hookInfos":[{"command":"notify.sh"},{"command":"make test"}]}`)
	assert.Len(t, stop.Elsewhere, 1)
}

// A command that only prints something is no request, whether or not its output is in the same
// batch. One that starts a turn is.
func TestReader_CommandsOfThePrompt(t *testing.T) {
	t.Parallel()
	const cost = "<command-name>/cost</command-name>\n<command-message>cost</command-message>\n<command-args></command-args>"
	const review = "<command-message>review</command-message>\n<command-name>/review</command-name>\n<command-args>the last change</command-args>"
	lines := []string{
		user(1, cost, ""), user(2, "<local-command-stdout>1 dollar</local-command-stdout>", ""),
		user(3, review, ""), says(4, "It is good."),
		user(5, cost, ""), user(6, "<local-command-stdout>2 dollars</local-command-stdout>", ""),
		user(7, "Thanks.", ""),
	}
	batch := readLines(t, mainFile, lines...)
	assert.Empty(t, batch.Dropped)
	assert.Equal(t, []string{"/review the last change", "Thanks."}, textsOf(batch, agentlog.Prompt))
	titles := textsOf(batch, agentlog.Title)
	assert.Equal(t, "/review the last change", titles[len(titles)-1])
	require.Len(t, batch.Requests, 2)
	assert.Equal(t, 1, batch.Requests[0].Number)
	assert.Equal(t, "m4", batch.Requests[0].Answer)
	assert.Equal(t, 2, batch.Requests[1].Number)

	// One batch per line.
	saved, last := "", 0
	dropped := make([]int, 0, 2)
	for _, l := range lines {
		r, err := newReader(mainFile, saved, nothingStored{})
		require.NoError(t, err)
		r.Line([]byte(l))
		batch, saved, err = r.Batch()
		require.NoError(t, err)
		assert.NotContains(t, saved, "the last change", "the state has no private text")
		dropped = append(dropped, batch.Dropped...)
		for i := range batch.Requests {
			last = batch.Requests[i].Number
		}
	}
	assert.Equal(t, []int{1, 2}, dropped)
	assert.Equal(t, 2, last)
}

type nothingStored struct{}

func (nothingStored) Step(string) (*agentlog.Step, string, error)        { return nil, "", nil }
func (nothingStored) HasRequest(string) (bool, error)                    { return false, nil }
func (nothingStored) Output(string) (text string, size int64, err error) { return "", 0, nil }
func (nothingStored) HasListed(agentlog.Extension) (bool, error)         { return false, nil }

// The user starts a skill with its name, and the model then gets it without a call. The agent's
// own commands look the same, but it does not list them.
func TestReader_SkillsWithoutACall(t *testing.T) {
	t.Parallel()
	typed := func(n int, name string) string {
		return user(n, "<command-message>"+name+"</command-message>\n<command-name>/"+name+"</command-name>", "")
	}
	const listing = `{"type":"attachment","timestamp":"2026-12-01T10:00:00Z","attachment":{"type":"skill_listing","content":"- shop:notes: Write notes\n- forms: Fill in"}}`
	const inUse = `{"type":"attachment","timestamp":"2026-12-01T10:09:00Z","attachment":{"type":"invoked_skills","skills":[{"name":"forms","content":"private"}]}}`
	lines := []string{
		typed(1, "shop:notes"), listing, says(2, "Done."), says(3, "And more."),
		typed(4, "review"), says(5, "Good."), user(6, "Thanks.", ""), says(7, "Bye."), inUse,
	}
	batch := readLines(t, mainFile, lines...)
	skills := map[string]string{}
	for i := range batch.Steps {
		skills[batch.Steps[i].SourceID] = batch.Steps[i].Skill
	}
	assert.Equal(t, map[string]string{"m2": "shop:notes", "m3": "", "m5": "", "m7": ""}, skills)
	require.Len(t, batch.Invoked, 1)
	assert.Equal(t, "forms", batch.Invoked[0].Skill)
	assert.False(t, batch.Invoked[0].At.IsZero())

	// The text of a skill after the prompt says more than a list. In a later batch, only its
	// folder has the name.
	expanded := []string{
		typed(1, "tidy"), user(2, "Base directory for this skill: /home/dev/.claude/skills/tidy\n\nTidy up.", `"isMeta":true,`), says(3, "Done."),
		user(4, "Go on.", ""), user(5, "Base directory for this skill: /home/dev/.claude/skills/other\n\nText.", `"isMeta":true,`), says(6, "Yes."),
		typed(7, "sk_live_x"), user(8, "Thanks.", ""), says(9, "Bye."),
	}
	saved, skills := "", map[string]string{}
	for _, all := range []bool{true, false} {
		var r *reader
		for i, l := range expanded {
			if i == 0 || !all {
				var err error
				r, err = newReader(mainFile, saved, nothingStored{})
				require.NoError(t, err)
			}
			r.Line([]byte(l))
			if all && i < len(expanded)-1 {
				continue
			}
			batch, state, err := r.Batch()
			require.NoError(t, err)
			assert.NotContains(t, state, "sk_live", "a name that is no skill can be anything")
			for i := range batch.Steps {
				skills[batch.Steps[i].SourceID] = batch.Steps[i].Skill
			}
			saved = state
		}
		assert.Equal(t, map[string]string{"m3": "tidy", "m6": "", "m9": ""}, skills)
		saved, skills = "", map[string]string{}
	}
}

// A prompt can start several skills, a subagent can get some before it starts, and the model can
// read the file of one itself.
func TestReader_MoreWaysToUseASkill(t *testing.T) {
	t.Parallel()
	typed := func(n int, skill, prompt string) string {
		return user(n, "<command-message>"+skill+"</command-message>\n<command-name>/"+skill+"</command-name>\n<command-args>now</command-args>", `"promptId":"`+prompt+`",`)
	}
	given := func(n int, skill, folder string) string {
		return line(n, "user", fmt.Sprintf(`"isMeta":true,"message":{"role":"user","content":[{"type":"text","text":"<command-name>%s</command-name>\n<skill-format>true</skill-format>"},{"type":"text","text":"Base directory for this skill: /p/skills/%s\n\nText."}]}`, skill, folder))
	}
	text := func(n int, skill string) string {
		return user(n, "Base directory for this skill: /home/dev/.claude/skills/"+skill+"\n\nText.", `"isMeta":true,`)
	}
	const installed, project = `{"file_path":"/home/dev/.claude/skills/tidy/SKILL.md"}`, `{"file_path":"/home/dev/shop/.claude/skills/tidy/SKILL.md"}`
	read := func(n int, file string) string {
		return calls(n, "Read", file) + "\n" + result(n+20, n, "Tidy up.", false, "")
	}
	edit := func(n int, denied bool) string {
		return calls(n, "Edit", installed) + "\n" + result(n+20, n, "x", denied, "")
	}
	bash := func(n int, command, output string, failed bool) string {
		return calls(n, "Bash", fmt.Sprintf(`{"command":%q}`, command)) + "\n" + result(n+20, n, output, failed, "")
	}
	subagent := &agentlog.Source{Agent: agentlog.ClaudeCode, Key: "k/a", MainKey: "k", SessionID: "s", Subagent: &agentlog.Subagent{}}
	for name, test := range map[string]struct {
		source  *agentlog.Source
		lines   []string
		started string
		invoked []string
	}{
		"two in one prompt":            {mainFile, []string{typed(1, "tidy", "p"), text(2, "tidy"), typed(3, "notes", "p"), text(4, "notes"), says(5, "Done.")}, "notes", []string{"tidy"}},
		"one, and a later text":        {mainFile, []string{typed(1, "tidy", "p"), text(2, "tidy"), says(3, "Done."), text(4, "notes")}, "tidy", nil},
		"only words":                   {mainFile, []string{user(1, "<command-name>/tidy</command-name>\n<command-args>/notes now</command-args>", ""), text(2, "tidy"), says(3, "Done.")}, "tidy", nil},
		"no answer":                    {mainFile, []string{typed(1, "sk_live_x", "p"), user(2, "Go on.", ""), says(3, "Done.")}, "", nil},
		"no command":                   {mainFile, []string{user(1, "Go on.", ""), text(2, "notes"), says(3, "Done.")}, "", nil},
		"given to a subagent":          {subagent, []string{user(1, "Look.", ""), given(2, "shop:tidy", "tidy"), given(3, "notes", "write-notes"), says(4, "Done.")}, "", []string{"shop:tidy", "notes"}},
		"called by a subagent":         {subagent, []string{user(1, "Look.", ""), calls(2, "Skill", `{"skill":"/tidy"}`), text(3, "tidy")}, "tidy", nil},
		"read":                         {mainFile, []string{user(1, "x", ""), read(2, installed)}, "tidy", nil},
		"of another place of settings": {mainFile, []string{user(1, "x", ""), read(2, `{"file_path":"/home/dev/.claude-work/skills/tidy/SKILL.md"}`)}, "tidy", nil},
		"printed":                      {mainFile, []string{user(1, "x", ""), bash(2, "cat ~/.claude/plugins/cache/shop/1/skills/tidy/SKILL.md", "Tidy up.", false)}, "tidy", nil},
		"by its place in the project":  {mainFile, []string{user(1, "x", ""), bash(2, "cat .claude/skills/{tidy,notes}/SKILL.md", "Tidy up.", false)}, "tidy", []string{"notes"}},
		"another command failed":       {mainFile, []string{user(1, "x", ""), bash(2, "cat .claude/skills/tidy/SKILL.md; grep x y", "Exit code 1\nTidy up.", true)}, "tidy", nil},
		"nothing to print":             {mainFile, []string{user(1, "x", ""), bash(2, "cat .claude/skills/tidy/SKILL.md", "Exit code 1\ncat: .claude/skills/tidy/SKILL.md: No such file or directory", true)}, "", nil},
		"not there":                    {mainFile, []string{user(1, "x", ""), calls(2, "Read", installed), result(3, 2, "File does not exist.", true, "")}, "", nil},
		"in one of two places":         {mainFile, []string{user(1, "x", ""), calls(2, "Read", project), calls(3, "Read", installed), result(4, 2, "File does not exist.", true, ""), result(5, 3, "Tidy up.", false, "")}, "tidy", nil},
		"started and read":             {mainFile, []string{user(1, "x", ""), calls(2, "Skill", `{"skill":"tidy"}`), read(3, installed), read(4, installed)}, "tidy", nil},
		"read and changed":             {mainFile, []string{user(1, "x", ""), read(2, installed), edit(3, false), read(4, installed)}, "", nil},
		"read, and no change":          {mainFile, []string{user(1, "x", ""), read(2, installed), edit(3, true)}, "tidy", nil},
		"read in a repository of it":   {mainFile, []string{user(1, "x", ""), read(2, `{"file_path":"/home/dev/shop/skills/tidy/SKILL.md"}`)}, "", nil},
		"read in one of plugins":       {mainFile, []string{user(1, "x", ""), read(2, `{"file_path":"/home/dev/plugins/shop/skills/tidy/SKILL.md"}`)}, "", nil},
		"another file is read":         {mainFile, []string{user(1, "x", ""), read(2, `{"file_path":"/home/dev/.claude/skills/tidy/notes.md"}`)}, "", nil},
	} {
		batch := readLines(t, test.source, strings.Split(strings.Join(test.lines, "\n"), "\n")...)
		started := ""
		for i := range batch.Steps {
			started += batch.Steps[i].Skill
		}
		var invoked []string
		for _, skill := range batch.Invoked {
			assert.False(t, skill.At.IsZero(), name)
			invoked = append(invoked, skill.Skill)
		}
		assert.Equal(t, test.started, started, name)
		assert.Equal(t, test.invoked, invoked, name)
	}
}

// The agent writes a prompt with two skills as two, and it is one request.
func TestReader_TwoSkillsAreOneRequest(t *testing.T) {
	t.Parallel()
	typed := func(n int, skill, id string) string {
		return user(n, "<command-name>/"+skill+"</command-name>\n<command-args>now</command-args>", `"promptId":"`+id+`",`)
	}
	at := func(l, clock string) string { return regexp.MustCompile(`09:\d\d:\d\d`).ReplaceAllString(l, clock) }
	text := func(n int) string { return user(n, "Base directory for this skill: /s\n\nText.", `"isMeta":true,`) }
	for name, test := range map[string]struct {
		between  []string
		second   string
		after    []string
		requests int
	}{
		"the same prompt":     {nil, at(typed(4, "notes", "p"), "09:01:30"), []string{text(5)}, 1},
		"another prompt":      {nil, at(typed(4, "notes", "q"), "09:01:00"), []string{text(5)}, 2},
		"no id, at once":      {nil, at(typed(4, "notes", ""), "09:01:01"), []string{text(5)}, 1},
		"no id, a later time": {nil, at(typed(4, "notes", ""), "09:01:09"), []string{text(5)}, 2},
		"much later":          {nil, at(typed(4, "notes", "p"), "09:30:00"), []string{text(5)}, 2},
		"interrupted":         {[]string{user(3, "[Request interrupted by user]", "")}, at(typed(4, "notes", "p"), "09:01:30"), []string{text(5)}, 2},
		"a local command":     {nil, at(typed(4, "cost", "p"), "09:01:30"), []string{user(5, "<local-command-stdout>$1</local-command-stdout>", "")}, 1},
		"written again":       {nil, at(typed(4, "notes", "p"), "09:01:30"), []string{text(5), at(typed(4, "notes", "p"), "09:01:30")}, 1},
	} {
		lines := append([]string{typed(1, "tidy", "p"), text(2)}, test.between...)
		lines = append(append(lines, test.second), test.after...)
		if name == "no id, at once" || name == "no id, a later time" {
			lines[0] = typed(1, "tidy", "")
		}
		if name == "written again" { // After more records than the state keeps.
			for i := range recentRecords + 1 {
				lines = slices.Insert(lines, 4, strings.Replace(line(5, "system", `"subtype":"x"`), `"u5"`, fmt.Sprintf(`"x%d"`, i), 1))
			}
		}
		lines = append(lines, says(6, "Done."))
		for _, byLine := range []bool{false, true} {
			parts := [][]string{lines}
			if byLine {
				parts = nil
				for _, l := range lines {
					parts = append(parts, []string{l})
				}
			}
			saved, numbers, answered, used := "", map[int]bool{}, 0, []string(nil)
			for _, part := range parts {
				r, err := newReader(mainFile, saved, nothingStored{})
				require.NoError(t, err)
				for _, l := range part {
					r.Line([]byte(l))
				}
				var batch *agentlog.Batch
				batch, saved, err = r.Batch()
				require.NoError(t, err)
				for i := range batch.Requests {
					numbers[batch.Requests[i].Number] = true
				}
				for _, number := range batch.Dropped {
					delete(numbers, number)
				}
				for i := range batch.Steps {
					answered = batch.Steps[i].Request
				}
				for _, invoked := range batch.Invoked {
					used = append(used, invoked.Skill)
				}
			}
			assert.Len(t, numbers, test.requests, "%s, line by line: %t", name, byLine)
			assert.Equal(t, test.requests, answered, "%s, line by line: %t", name, byLine)
			assert.Len(t, used, 1, "%s, line by line: %t", name, byLine)
		}
	}
}

// A fork can have the folder of the other session in what it copied. What the user let Continua
// read goes by Where, so it has to say the same.
func TestReader_FolderOfAFork(t *testing.T) {
	t.Parallel()
	copied := user(1, "Plan it", `"cwd":"/home/dev/other","forkedFrom":{"sessionId":"o","messageUuid":"u1"},`)
	long := strings.Replace(copied, "Plan it", strings.Repeat("Plan it. ", maxWhere/8), 1)
	for _, tc := range []struct {
		lines       []string
		want, where string
	}{
		{[]string{copied, user(2, "Go on", `"cwd":"/home/dev/shop",`)}, "/home/dev/shop", "/home/dev/shop"},
		{[]string{copied}, "/home/dev/other", ""},
		{[]string{copied, long, user(2, "Go on", `"cwd":"/home/dev/shop",`)}, "/home/dev/shop", ""},
	} {
		assert.Equal(t, tc.want, readLines(t, mainFile, tc.lines...).Folder)
		path := filepath.Join(t.TempDir(), "s.jsonl")
		require.NoError(t, os.WriteFile(path, []byte(strings.Join(tc.lines, "\n")+"\n"), 0o600))
		where, err := NewHistory("").Where(&agentlog.File{Path: path})
		require.NoError(t, err)
		assert.Equal(t, tc.where, where)
	}

	first, err := newReader(mainFile, "", nil)
	require.NoError(t, err)
	first.Line([]byte(copied))
	batch, state, err := first.Batch()
	require.NoError(t, err)
	assert.False(t, batch.Moved)
	second, err := newReader(mainFile, state, nil)
	require.NoError(t, err)
	second.Line([]byte(user(2, "Go on", `"cwd":"/home/dev/shop",`)))
	batch, state, err = second.Batch()
	require.NoError(t, err)
	assert.Equal(t, "/home/dev/shop", batch.Folder)
	assert.True(t, batch.Moved)
	third, err := newReader(mainFile, state, nil)
	require.NoError(t, err)
	third.Line([]byte(user(3, "Go on", `"cwd":"/home/dev/shop/web",`)))
	batch, _, err = third.Batch()
	require.NoError(t, err)
	assert.False(t, batch.Moved)
}

func TestReader_Title(t *testing.T) {
	t.Parallel()
	ai := func(title string) string { return fmt.Sprintf(`{"type":"ai-title","aiTitle":%q}`, title) }
	last := func(lines ...string) string {
		titles := textsOf(readLines(t, mainFile, lines...), agentlog.Title)
		return titles[len(titles)-1]
	}
	assert.Equal(t, "one", last(user(1, "one", ""), user(2, "two", "")))
	assert.Equal(t, "B", last(user(1, "one", ""), ai("A"), ai("B"), user(2, "two", "")))
	assert.Equal(t, "mine", last(user(1, "one", ""), `{"type":"custom-title","customTitle":"mine"}`, ai("A")))
}

// A new version of the agent brings what the reader does not know. It counts it, and takes
// the rest of the record.
func TestReader_FormatChanges(t *testing.T) {
	t.Parallel()
	batch := readLines(t, mainFile,
		user(1, "one", ""),
		line(2, "assistant", `"message":{"id":"m2","model":"model","usage":{"input_tokens":"many","output_tokens":7},"content":[{"type":"text","text":"hi"}]}`),
		line(2, "assistant", `"message":{"id":"m2","model":"model","content":[{"type":"text","text":"the same record again"}]}`),
		`{"type":"user","message":"a text"}`,
		`{"type":"brand-new"}`, `{"no":"type"}`, `[1]`, `"text"`, `{"type":`,
	)
	assert.Equal(t, int64(7), batch.Steps[0].Tokens.Output)
	assert.Equal(t, []string{"hi"}, textsOf(batch, agentlog.Output))
	assert.Equal(t, int64(3), batch.SkippedLines)
	assert.Equal(t, int64(6), batch.Records)
	assert.Equal(t, int64(4), batch.KnownRecords)
	names := make([]string, len(batch.Unknowns))
	for i, u := range batch.Unknowns {
		names[i] = fmt.Sprintf("%s %s %d", u.Level, u.Name, u.Count)
		assert.Equal(t, "2.1.0", u.Version)
	}
	assert.Equal(t, []string{
		"missing_field message.usage.input_tokens 1", "missing_field message 1", "missing_field timestamp 1",
		"record_type brand-new 1", "record_type  1",
	}, names)
}

// A session continued in the middle of a call, or of an answer, goes on with what is stored.
func TestReader_GoesOnWithStoredSteps(t *testing.T) {
	t.Parallel()
	first, err := newReader(mainFile, "", nil)
	require.NoError(t, err)
	first.Line([]byte(user(1, "go", "")))
	first.Line([]byte(calls(2, "Bash", `{"command":"make"}`)))
	batch, saved, err := first.Batch()
	require.NoError(t, err)

	second, err := newReader(mainFile, saved, storedSteps(batch.Steps))
	require.NoError(t, err)
	second.Line([]byte(strings.Replace(says(3, "wait"), `"m3"`, `"m2"`, 1)))
	second.Line([]byte(result(4, 2, "done", false, "")))
	batch, _, err = second.Batch()
	require.NoError(t, err)
	require.Len(t, batch.Steps, 2)
	at := func(minute int) time.Time { return time.Date(2026, 3, 14, 9, minute, 0, 0, time.UTC) }
	assert.Equal(t, []int64{1, 2}, []int64{batch.Steps[0].Seq, batch.Steps[1].Seq})
	assert.Equal(t, at(3), batch.Steps[0].End)
	assert.Equal(t, agentlog.OK, batch.Steps[1].Mark)
	require.Len(t, batch.Requests, 1)
	assert.Equal(t, at(4), batch.Requests[0].End)
}

type storedSteps []agentlog.Step

func (s storedSteps) Step(id string) (step *agentlog.Step, command string, err error) {
	for i := range s {
		if s[i].SourceID == id {
			copied := s[i]
			return &copied, "", nil
		}
	}
	return nil, "", nil
}
func (storedSteps) HasRequest(string) (bool, error)                    { return false, nil }
func (storedSteps) Output(string) (text string, size int64, err error) { return "", 0, nil }
func (storedSteps) HasListed(agentlog.Extension) (bool, error)         { return false, nil }

// What changes the price of an answer can be in one of its records only.
func TestReader_CacheForAnHourAndFastMode(t *testing.T) {
	t.Parallel()
	answer := func(n int, id, usage string) string {
		return line(n, "assistant", fmt.Sprintf(`"message":{"id":%q,"model":"claude-opus-5-6","usage":{%s},"content":[{"type":"text","text":"hi"}]}`, id, usage))
	}
	batch := readLines(t, mainFile, user(0, "go", ""),
		answer(1, "a", `"cache_creation_input_tokens":100,"cache_creation":{"ephemeral_5m_input_tokens":60,"ephemeral_1h_input_tokens":40},"speed":"fast"`),
		answer(2, "a", `"cache_creation_input_tokens":100,"output_tokens":7`),
		answer(3, "b", `"cache_creation_input_tokens":100,"speed":"standard"`),
	)
	require.Len(t, batch.Steps, 2)
	first, second := batch.Steps[0], batch.Steps[1]
	assert.Equal(t, agentlog.Tokens{CacheWrite: 100, Output: 7}, first.Tokens)
	assert.Equal(t, int64(40), first.CacheWriteLong)
	assert.True(t, first.Fast)
	assert.Zero(t, second.CacheWriteLong)
	assert.False(t, second.Fast)
}

// After a crash the agent can write the last records again. They count once, also when the
// first ones were in a batch before.
func TestReader_RecordsWrittenAgain(t *testing.T) {
	t.Parallel()
	first, err := newReader(mainFile, "", nil)
	require.NoError(t, err)
	for n := range 3 * recentRecords {
		first.Line([]byte(says(n+1, "hi")))
	}
	batch, saved, err := first.Batch()
	require.NoError(t, err)
	assert.Less(t, len(saved), 60*recentRecords, "the state stays small")
	second, err := newReader(mainFile, saved, storedSteps(batch.Steps))
	require.NoError(t, err)
	second.Line([]byte(says(3*recentRecords, "hi")))
	second.Line([]byte(says(2*recentRecords+1, "hi")))
	batch, _, err = second.Batch()
	require.NoError(t, err)
	assert.Equal(t, int64(2), batch.Records)
	assert.Empty(t, batch.Texts)
	assert.Empty(t, batch.Steps)
}

// Several commands in a row that only print something leave no request, wherever a batch ends.
func TestReader_StackedCommands(t *testing.T) {
	t.Parallel()
	const cost = "<command-name>/cost</command-name>"
	const printed = "<local-command-stdout>1 dollar</local-command-stdout>"
	lines := []string{
		user(1, "go", ""), user(2, cost, ""), user(3, cost, ""), user(4, cost, ""),
		user(5, printed, ""), user(6, printed, ""), user(7, printed, ""), user(8, "on", ""),
	}
	for end := range len(lines) {
		requests := map[int]string{}
		take := func(batch *agentlog.Batch) {
			for _, n := range batch.Dropped {
				delete(requests, n)
			}
			for i := range batch.Requests {
				requests[batch.Requests[i].Number] = batch.Requests[i].RecordID
			}
		}
		first, err := newReader(mainFile, "", nil)
		require.NoError(t, err)
		for _, l := range lines[:end] {
			first.Line([]byte(l))
		}
		batch, saved, err := first.Batch()
		require.NoError(t, err)
		take(batch)
		second, err := newReader(mainFile, saved, nothingStored{})
		require.NoError(t, err)
		for _, l := range lines[end:] {
			second.Line([]byte(l))
		}
		batch, _, err = second.Batch()
		require.NoError(t, err)
		take(batch)
		assert.Equal(t, map[int]string{1: "u1", 2: "u8"}, requests, "a batch of %d lines", end)
	}
}

// Text that only looks like something of the agent stays what it is.
func TestReader_TextThatQuotesTheAgent(t *testing.T) {
	t.Parallel()
	const quote = "What does <command-name>/cost</command-name> mean?"
	batch := readLines(t, mainFile, user(1, quote, ""))
	assert.Equal(t, []string{quote}, textsOf(batch, agentlog.Prompt))

	batch = readLines(t, mainFile, user(1, "go", ""), line(2, "attachment", fmt.Sprintf(`"attachment":{"type":"skill_listing","content":%q}`,
		"- review: Reads a change.\n- shop:release\n- Ask Ann about the prices\n  - deep: no\n- two words: no\n")))
	assert.Equal(t, []agentlog.Extension{{Kind: agentlog.Skill, Name: "review"}, {Kind: agentlog.Skill, Name: "shop:release"}}, batch.Listed)
}

// The list can have only the name of a skill, and a description can have several lines.
func TestReader_SkillsWithoutADescription(t *testing.T) {
	t.Parallel()
	list := func(n int, text string) string {
		return line(n, "attachment", fmt.Sprintf(`"attachment":{"type":"skill_listing","content":%q}`, text))
	}
	batch := readLines(t, mainFile, user(1, "go", ""),
		list(2, "- review: Reads a change.\n- shop:release\n- notes: Writes them.\n  - Or reads them.\n- tidy: \n- last"),
		list(3, "- last: Comes later.\n- review"))
	assert.Equal(t, []agentlog.Shown{
		{Skill: "review", Description: true}, {Skill: "shop:release"}, {Skill: "notes", Description: true}, {Skill: "tidy"}, {Skill: "last", Description: true},
	}, batch.Shown)
	assert.Len(t, batch.Listed, 5)
}

// What comes before the first time has none: a message is left out, and a title gets the first.
func TestReader_BeforeTheFirstTime(t *testing.T) {
	t.Parallel()
	batch := readLines(t, mainFile,
		`{"type":"custom-title","customTitle":"mine"}`,
		`{"type":"user","uuid":"u0","message":{"role":"user","content":"lost"}}`,
		user(1, "go", ""),
	)
	assert.Equal(t, []string{"go"}, textsOf(batch, agentlog.Prompt))
	assert.Equal(t, []string{"mine"}, textsOf(batch, agentlog.Title))
	for _, text := range batch.Texts {
		assert.Equal(t, time.Date(2026, 3, 14, 9, 1, 0, 0, time.UTC), text.At)
	}
	require.Len(t, batch.Unknowns, 1)
	assert.Equal(t, "timestamp", batch.Unknowns[0].Name)
}
