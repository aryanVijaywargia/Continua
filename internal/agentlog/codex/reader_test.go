package codex

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/build"
)

var mainFile = &agentlog.Source{Agent: agentlog.Codex, Key: "k", MainKey: "k", SessionID: "s"}

// line returns a record. The minute in its time is n.
func line(n int, kind, payload string) string {
	return fmt.Sprintf(`{"timestamp":"2026-03-14T09:%02d:00.000Z","type":%q,"payload":%s}`, n, kind, payload)
}

func meta(fields string) string {
	return line(0, "session_meta", `{"id":"t1","cwd":"/a","cli_version":"0.146.0"`+fields+`}`)
}

func itemOf(n int, fields string) string {
	return line(n, "event_msg", `{"type":"item_completed","item":{`+fields+`}}`)
}

func user(n int, text string) string {
	return itemOf(n, fmt.Sprintf(`"type":"UserMessage","id":"u%d","content":[{"type":"text","text":%q}]`, n, text))
}

func calls(n int, tool, args string) string {
	return line(n, "response_item", fmt.Sprintf(`{"type":"function_call","call_id":"c%d","name":%q,"arguments":%q}`, n, tool, args))
}

func runs(n int, source string) string {
	return line(n, "response_item", fmt.Sprintf(`{"type":"custom_tool_call","call_id":"c%d","name":"exec","input":%q}`, n, source))
}

func returns(n, call int, output any) string {
	data, err := json.Marshal(output)
	if err != nil {
		panic(err)
	}
	return line(n, "response_item", fmt.Sprintf(`{"type":"function_call_output","call_id":"c%d","output":%s}`, call, data))
}

func scriptOutput(status string, texts ...string) []contentPart {
	parts := make([]contentPart, 0, 1+len(texts))
	parts = append(parts, contentPart{Type: "input_text", Text: "Script " + status + "\nWall time 0.1 seconds\nOutput:\n"})
	for _, text := range texts {
		parts = append(parts, contentPart{Type: "input_text", Text: text})
	}
	return parts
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

func textsWith(batch *agentlog.Batch, role agentlog.Role) []string {
	var texts []string
	for i := range batch.Texts {
		if batch.Texts[i].Role == role {
			texts = append(texts, batch.Texts[i].Text)
		}
	}
	return texts
}

const (
	refused = `exec_command failed: CreateProcess { message: "Rejected(\"rejected by user\")" }`
	oneCall = `const r = await tools.exec_command({cmd:"make"}); text(r)`
)

func TestReader_Marks(t *testing.T) {
	t.Parallel()
	command, program := calls(1, "exec_command", `{"cmd":"make"}`), runs(1, oneCall)
	ended := func(code string) string {
		return itemOf(2, `"type":"CommandExecution","id":"c1","command":["bash","-lc","make"],"status":"completed","aggregated_output":"x"`+code)
	}
	tests := []struct {
		name  string
		lines []string
		want  agentlog.Mark
	}{
		{"no result", []string{command}, agentlog.NoResult},
		{"good", []string{command, returns(2, 1, "Wall time: 0.1 seconds\nProcess exited with code 0\nOutput:\nx")}, agentlog.OK},
		{"failed", []string{command, returns(2, 1, "Wall time: 0.1 seconds\nProcess exited with code 2\nOutput:\nx")}, agentlog.Failed},
		{"an old version", []string{command, returns(2, 1, `{"output":"x","metadata":{"exit_code":3}}`)}, agentlog.Failed},
		{"it still runs", []string{command, returns(2, 1, "Wall time: 1 seconds\nProcess running with session ID 4\nOutput:\nx")}, agentlog.NoResult},
		{"an output that quotes a code", []string{command, returns(2, 1, "Process exited with code 2")}, agentlog.NoResult},
		{"refused", []string{command, returns(2, 1, refused)}, agentlog.Denied},
		{"refused, plain", []string{command, returns(2, 1, "exec command rejected by user")}, agentlog.Denied},
		{"a command that quotes a refusal", []string{command, returns(2, 1, "Process exited with code 0\nOutput:\n"+refused)}, agentlog.OK},
		{"a hook", []string{command, returns(2, 1, "Command blocked by PreToolUse hook: no")}, agentlog.HookBlocked},
		{"stopped", []string{command, returns(2, 1, "Wall time: 0.1 seconds\naborted by user")}, agentlog.Interrupted},
		{"it could not start", []string{command, returns(2, 1, "exec_command failed: no such folder")}, agentlog.Failed},
		{"an item", []string{command, ended(`,"exit_code":1`)}, agentlog.Failed},
		{"an item without a code", []string{command, ended("")}, agentlog.NoResult},
		{"an item after a signal", []string{command, ended(`,"exit_code":-1`)}, agentlog.Interrupted},
		{"an item, then the output", []string{command, ended(`,"exit_code":1`), returns(3, 1, "x")}, agentlog.Failed},
		{"a program says nothing about its command", []string{program, returns(2, 1, scriptOutput("completed", "all good"))}, agentlog.NoResult},
		{"a program that prints the result", []string{program, returns(2, 1, scriptOutput("completed", `{"wall_time_seconds":1,"exit_code":2,"output":"x"}`))}, agentlog.Failed},
		{"a program that prints only the output", []string{runs(1, `const r = await tools.exec_command({cmd:"cat old.json"}); text(r.output)`), returns(2, 1, scriptOutput("completed", `{"wall_time_seconds":1,"exit_code":2,"output":"x"}`))}, agentlog.NoResult},
		{"a patch in a program", []string{runs(1, `await tools.apply_patch("x")`), returns(2, 1, scriptOutput("completed", ""))}, agentlog.OK},
		{"a patch whose error the program catches", []string{runs(1, `try { await tools.apply_patch("x") } catch (e) { text(String(e)) }`), returns(2, 1, scriptOutput("completed", "Error: no"))}, agentlog.NoResult},
		{"that patch with an item", []string{runs(1, `try { await tools.apply_patch("x") } catch (e) { text(String(e)) }`), itemOf(2, `"type":"FileChange","id":"e1","status":"completed","changes":{}`), returns(3, 1, scriptOutput("completed", ""))}, agentlog.OK},
		{"a program that repeats an error", []string{runs(1, `await tools.apply_patch("x"); throw new Error(log)`), returns(2, 1, scriptOutput("failed", "Script error:\nError: apply_patch verification failed: x"))}, agentlog.NoResult},
		{"an MCP tool in a program", []string{runs(1, `await tools.mcp__a__b({})`), returns(2, 1, scriptOutput("completed", ""))}, agentlog.NoResult},
		{"an MCP tool whose result is printed", []string{runs(1, `text(await tools.mcp__a__b({}))`), returns(2, 1, scriptOutput("completed", `{"content":[{"type":"text","text":"x"}]}`))}, agentlog.OK},
		{"an MCP tool whose error is printed", []string{runs(1, `text(await tools.mcp__a__b({}))`), returns(2, 1, scriptOutput("completed", `{"content":[],"isError":true}`))}, agentlog.Failed},
		{"an MCP tool that returns such a text", []string{runs(1, `const r = await tools.mcp__a__b({}); text(r.content[0].text)`), returns(2, 1, scriptOutput("completed", `{"content":[],"isError":true}`))}, agentlog.NoResult},
		{"a program with an item", []string{program, itemOf(2, `"type":"CommandExecution","id":"exec-1","command":["bash","-lc","make"],"exit_code":0,"aggregated_output":"x"`), returns(3, 1, scriptOutput("completed", "x"))}, agentlog.OK},
		{"refused in a program", []string{program, returns(2, 1, scriptOutput("failed", "Script error:\n"+refused))}, agentlog.Denied},
		{"a program that failed", []string{runs(1, "boom()"), returns(2, 1, scriptOutput("failed", "Script error:\nboom"))}, agentlog.Failed},
		{"a refused patch", []string{calls(1, "apply_patch", `{}`), returns(2, 1, "patch rejected by user")}, agentlog.Denied},
		{"a tool that starts with an error", []string{calls(1, "find_logs", `{}`), returns(2, 1, "Error: disk full (12 times)")}, agentlog.NoResult},
		{"an MCP tool that starts with an error", []string{calls(1, "find_logs", `{}`), returns(2, 1, "Wall time: 0.1 seconds\nOutput:\nerror: x")}, agentlog.NoResult},
		{"a tool that has an error later", []string{calls(1, "find_logs", `{}`), returns(2, 1, "1 line\nError: disk full")}, agentlog.OK},
		{"a tool that prints an exit code", []string{calls(1, "find_logs", `{}`), returns(2, 1, "Exit code: 1\nOutput:\nx")}, agentlog.OK},
		{"a patch with an exit code", []string{calls(1, "apply_patch", `{}`), returns(2, 1, "Exit code: 1\nWall time: 0 seconds\nOutput:\nx")}, agentlog.Failed},
		{"a shell whose command is not known", []string{calls(1, "shell", `{}`), returns(2, 1, "Exit code: 1\nWall time: 0 seconds\nOutput:\nx")}, agentlog.Failed},
		{"Codex cannot make the call", []string{calls(1, "find_logs", `{}`), returns(2, 1, "unsupported call: find_logs")}, agentlog.Failed},
		{"another tool", []string{calls(1, "update_plan", `{}`), returns(2, 1, "Plan updated")}, agentlog.OK},
		{"an MCP tool that failed", []string{calls(1, "t", `{}`), itemOf(2, `"type":"McpToolCall","id":"c1","server":"s","tool":"t","status":"completed","result":{"content":[],"isError":true}`)}, agentlog.Failed},
		{"a refused MCP tool", []string{calls(1, "t", `{}`), itemOf(2, `"type":"McpToolCall","id":"c1","server":"s","tool":"t","status":"failed","error":{"message":"user rejected MCP tool call"}`)}, agentlog.Denied},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			batch := readLines(t, mainFile, append([]string{meta(""), user(0, "go")}, tt.lines...)...)
			require.Len(t, batch.Steps, 2)
			assert.Equal(t, tt.want, batch.Steps[1].Mark)
			assert.Empty(t, batch.Unknowns)
		})
	}
}

func TestReader_ACommandThatRunsOn(t *testing.T) {
	t.Parallel()
	batch := readLines(t, mainFile, meta(""), user(0, "go"),
		calls(1, "exec_command", `{"cmd":"go test ./..."}`), returns(2, 1, "Process running with session ID 4\nOutput:\n--- FAIL: TestA (0.00s)\n"),
		calls(3, "write_stdin", `{"session_id":4,"chars":""}`), returns(4, 3, "Process exited with code 1\nOutput:\nFAIL\n"))
	require.Len(t, batch.Steps, 4)
	command, wait := batch.Steps[1], batch.Steps[3]
	assert.Equal(t, []any{agentlog.Failed, 3 * time.Minute}, []any{command.Mark, command.End.Sub(command.Start)})
	assert.Equal(t, agentlog.OK, wait.Mark, "the call that waits did not fail")
	last := batch.Commands[len(batch.Commands)-1]
	assert.Equal(t, []any{"failed", "--- FAIL: TestA (0.00s)"}, []any{last.CheckVerdict, last.Evidence}, "from the first part")
	assert.Contains(t, textsWith(batch, agentlog.Output), "--- FAIL: TestA (0.00s)\nFAIL\n")
}

// A program that is stopped still gets the item of its call, which is no call of its own. The
// same command in a later turn is another call.
func TestReader_AProgramThatIsStopped(t *testing.T) {
	t.Parallel()
	stopped := itemOf(3, `"type":"CommandExecution","id":"exec-1","command":["bash","-lc","make"],"exit_code":-1`)
	lines := []string{meta(""), user(0, "go"), runs(1, oneCall), returns(2, 1, "aborted by user after 4.8s")}
	assert.Len(t, readLines(t, mainFile, append(lines, stopped)...).Steps, 2)
	next := line(3, "event_msg", `{"type":"task_started","turn_id":"x"}`)
	assert.Len(t, readLines(t, mainFile, append(lines, next, user(3, "again"), stopped)...).Steps, 3)
}

func TestReader_Prompts(t *testing.T) {
	t.Parallel()
	subagent := *mainFile
	subagent.Subagent = &agentlog.Subagent{ID: "a", Task: "look around"}
	message := func(text string) string {
		return line(1, "event_msg", fmt.Sprintf(`{"type":"user_message","message":%q}`, text))
	}
	tests := []struct {
		name, line, meta string
		source           *agentlog.Source
		// want is "" when the line starts no request.
		want  string
		typed bool
	}{
		{name: "typed", line: user(1, "do it"), want: "do it", typed: true},
		{name: "an old version", line: message("do it"), want: "do it", typed: true},
		{name: "from a program", line: user(1, "do it"), meta: `,"originator":"codex_exec"`, want: "do it"},
		{name: "in an editor", line: user(1, "# Context from my IDE setup:\n\n## Open tabs:\n- a.go\n\n## My request for Codex:\ndo it"), want: "do it", typed: true},
		{name: "of a subagent", line: user(1, "do it"), source: &subagent, want: "do it"},
		{name: "a sealed task", line: line(1, "response_item", `{"type":"agent_message","id":"m","content":[{"type":"input_text","text":"Message Type: NEW_TASK\nPayload:\n"},{"type":"encrypted_content","encrypted_content":"x"}]}`), source: &subagent, want: "look around"},
		{name: "an answer of a subagent", line: line(1, "response_item", `{"type":"agent_message","id":"m","content":[{"type":"input_text","text":"Message Type: FINAL_ANSWER\nPayload:\nx"}]}`)},
		{name: "the environment", line: user(1, "<environment_context>\n</environment_context>")},
		{name: "the rules of the repository", line: user(1, "# AGENTS.md instructions for /a")},
		{name: "a skill", line: user(1, "<skill>\n<name>x</name></skill>")},
		{name: "a stop", line: message("<turn_aborted>\n</turn_aborted>")},
		{name: "nothing", line: user(1, "  ")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			source := mainFile
			if tt.source != nil {
				source = tt.source
			}
			batch := readLines(t, source, meta(tt.meta), tt.line)
			if tt.want == "" {
				assert.Empty(t, batch.Requests)
				return
			}
			require.Len(t, batch.Requests, 1)
			assert.Equal(t, tt.typed, batch.Requests[0].Typed)
			assert.Equal(t, []string{tt.want}, textsWith(batch, agentlog.Prompt))
		})
	}
	both := readLines(t, mainFile, meta(""), message("do it"), user(1, "do it"))
	assert.Len(t, both.Requests, 1, "one prompt in two forms")
	twice := readLines(t, mainFile, meta(""), message("do it"), calls(1, "x", "{}"), message("do it"))
	assert.Len(t, twice.Requests, 2, "the same words again")
}

// What the user ran in the prompt of Codex is in no step.
func TestReader_Elsewhere(t *testing.T) {
	t.Parallel()
	for _, ran := range []string{
		user(2, "<user_shell_command>\n<command>go test</command>\n</user_shell_command>"),
		itemOf(2, `"type":"CommandExecution","id":"exec-1","source":"user_shell","command":["bash","-lc","go test"],"exit_code":0`),
	} {
		batch := readLines(t, mainFile, meta(""), user(1, "do it"), ran)
		assert.Len(t, batch.Elsewhere, 1)
		assert.Empty(t, batch.Steps)
		assert.Len(t, batch.Requests, 1)
	}
}

func TestReader_Tokens(t *testing.T) {
	t.Parallel()
	count := func(n, total, last int) string {
		return line(n, "event_msg", fmt.Sprintf(
			`{"type":"token_count","info":{"total_token_usage":{"total_tokens":%d},"last_token_usage":{"input_tokens":%d,"cached_input_tokens":10,"output_tokens":5}}}`, total, last))
	}
	record := func(n int, id string) string {
		return line(n, "token_usage_record", fmt.Sprintf(
			`{"response_id":%q,"model":"gpt-6.2-sol","usage":{"input_tokens":100,"cached_input_tokens":60,"cache_write_input_tokens":30,"output_tokens":5}}`, id))
	}
	sum := func(batch *agentlog.Batch) (steps int, tokens agentlog.Tokens) {
		for i := range batch.Steps {
			tokens.Input += batch.Steps[i].Tokens.Input
			tokens.Output += batch.Steps[i].Tokens.Output
			if batch.Steps[i].Kind == agentlog.Answer {
				steps++
			}
		}
		return steps, tokens
	}
	// The same count comes again after the result of a call.
	steps, tokens := sum(readLines(t, mainFile, meta(""), user(0, "go"), calls(1, "x", "{}"), count(1, 100, 30), returns(2, 1, "x"), count(2, 100, 30), calls(3, "x", "{}"), count(3, 200, 40)))
	assert.Equal(t, 2, steps)
	assert.Equal(t, agentlog.Tokens{Input: 50, Output: 10}, tokens)
	// A late copy of a turn of the source has a total of that one.
	const fork, old, own = "019a0000-0000-7000-8000-000000000000", "01990000-0000-7000-8000-000000000000", "019b0000-0000-7000-8000-000000000000"
	turn := func(id string) string {
		return line(1, "event_msg", `{"type":"task_started","turn_id":"`+id+`"}`)
	}
	steps, tokens = sum(readLines(t, mainFile, line(0, "session_meta", `{"id":"`+fork+`","forked_from_id":"x"}`), turn(old), count(0, 90, 90),
		turn(own), user(1, "go"), calls(1, "x", "{}"), count(1, 90, 90), count(1, 120, 30), turn(old), count(1, 70, 70), turn(own), count(1, 120, 30)))
	assert.Equal(t, 1, steps)
	assert.Equal(t, agentlog.Tokens{Input: 20, Output: 5}, tokens)
	// With a record for each answer, the counts say nothing new.
	batch := readLines(t, mainFile, meta(""), user(0, "go"), calls(1, "x", "{}"), record(1, "r1"), count(1, 100, 30), record(2, "r2"), count(2, 200, 40))
	require.Len(t, batch.Steps, 3)
	assert.Equal(t, agentlog.Tokens{Input: 10, CacheWrite: 30, CacheRead: 60, Output: 5}, batch.Steps[0].Tokens)
	assert.Equal(t, []string{"gpt-6.2-sol", "answer:r2"}, []string{batch.Steps[2].Name, batch.Steps[2].SourceID}, "an answer with only reasoning")
}

func TestReader_ForksHaveCopies(t *testing.T) {
	t.Parallel()
	const own = "019a0000-0000-7000-8000-000000000000"
	turn := func(id, text string) []string {
		return []string{line(1, "event_msg", `{"type":"task_started","turn_id":"`+id+`"}`), itemOf(1, `"type":"UserMessage","id":"`+id+`","content":[{"type":"text","text":"`+text+`"}]`)}
	}
	first := line(1, "session_meta", `{"id":"`+own+`","timestamp":"2026-03-14T09:01:00Z","forked_from_id":"x","cli_version":"1"}`)
	lines := append([]string{first}, turn("01990000-0000-7000-8000-000000000000", "old")...)
	batch := readLines(t, mainFile, append(lines, turn("019b0000-0000-7000-8000-000000000000", "new")...)...)
	assert.Equal(t, []string{"new"}, textsWith(batch, agentlog.Prompt))
	// A large source takes longer to copy. Its turns say more than the time.
	lines = append([]string{first}, turn("01990000-0000-7000-8000-000000000000", "old")...)
	batch = readLines(t, mainFile, append(lines, line(2, "event_msg", `{"type":"user_message","message":"late copy"}`))...)
	assert.Empty(t, textsWith(batch, agentlog.Prompt))
	// The records after a mark of the version count as its own.
	ordinal := func(n int, record string) string { return fmt.Sprintf(`{"ordinal":%d,%s`, n, record[1:]) }
	batch = readLines(t, mainFile, ordinal(0, line(1, "session_meta", `{"id":"`+own+`","forked_from_id":"x","subagent_history_start_ordinal":2}`)),
		ordinal(1, user(1, "old")), ordinal(2, user(2, "new")))
	assert.Equal(t, []string{"new"}, textsWith(batch, agentlog.Prompt))
}

// A subagent can have a mark that is behind all its records. Then the ids of the turns decide,
// and a late record of an old turn is still a copy.
func TestReader_SubagentWithALateMark(t *testing.T) {
	t.Parallel()
	const own, old, new = "019a0000-0000-7000-8000-000000000000", "01990000-0000-7000-8000-000000000000", "019b0000-0000-7000-8000-000000000000"
	var lines []string
	add := func(n int, kind, payload string) {
		lines = append(lines, fmt.Sprintf(`{"ordinal":%d,%s`, len(lines), line(n, kind, payload)[1:]))
	}
	turn := func(n int, id string) { add(n, "event_msg", `{"type":"task_started","turn_id":"`+id+`"}`) }
	command := func(n int, turn, id string) {
		add(n, "event_msg", `{"type":"item_completed","turn_id":"`+turn+`","item":{"type":"CommandExecution","id":"`+id+`","command":["bash","-lc","ls"],"status":"completed","exit_code":0,"aggregated_output":"a"}}`)
	}
	call := func(n int, id string) {
		add(n, "response_item", `{"type":"function_call","call_id":"`+id+`","name":"look","arguments":"{}"}`)
	}
	callOf := func(n int, turn, id string) {
		add(n, "response_item", `{"type":"function_call","call_id":"`+id+`","name":"look","arguments":"{}","internal_chat_message_metadata_passthrough":{"turn_id":"`+turn+`"}}`)
	}
	add(1, "session_meta", `{"id":"`+own+`","timestamp":"2026-03-14T09:01:00Z","forked_from_id":"x","parent_thread_id":"x","subagent_history_start_ordinal":12}`)
	turn(1, old)
	call(1, "copied")
	command(1, old, "exec-1")
	// Copying took long, so the time says nothing.
	call(2, "copied-late")
	turn(3, new)
	call(3, "own")
	command(3, old, "exec-2")
	add(3, "turn_context", `{"turn_id":"`+old+`"}`)
	callOf(3, old, "copied-too")
	command(3, new, "exec-3")
	call(3, "own-too")
	command(3, old, "exec-4") // After the mark.

	source := &agentlog.Source{Agent: agentlog.Codex, Key: "k2", MainKey: "k", SessionID: "s", Subagent: &agentlog.Subagent{ID: own}}
	batch := readLines(t, source, lines...)
	ids := make([]string, len(batch.Steps))
	for i := range batch.Steps {
		ids[i] = batch.Steps[i].SourceID
	}
	assert.Equal(t, []string{"answer:own", "own", "exec-3", "own-too"}, ids)
}

func TestReader_PromptOfAProgram(t *testing.T) {
	t.Parallel()
	const prompt = "<task>\nLook at the lexer.\n</task>"
	assert.Equal(t, []string{prompt}, textsWith(readLines(t, mainFile, meta(""), user(1, prompt)), agentlog.Prompt))
	subagent := &agentlog.Source{Agent: agentlog.Codex, Key: "k2", MainKey: "k", SessionID: "s", Subagent: &agentlog.Subagent{ID: "t1"}}
	assert.Empty(t, textsWith(readLines(t, subagent, meta(""), user(1, prompt)), agentlog.Prompt))
}

func TestReader_Skills(t *testing.T) {
	t.Parallel()
	batch := readLines(t, mainFile, meta(""),
		line(0, "response_item", `{"type":"message","role":"developer","content":[{"type":"input_text","text":"<skills_instructions>\n## Skills\n- pdf: Fill in: forms (file: /s/pdf/SKILL.md)\n- no skill\n</skills_instructions>"}]}`),
		user(0, "use $notes"), line(0, "response_item", `{"type":"message","role":"user","content":[{"type":"input_text","text":"<skill>\n<name>notes</name>\nx</skill>"}]}`),
		calls(1, "exec_command", `{"cmd":"sed -n '1,200p' /home/dev/.codex/skills/pdf/SKILL.md"}`), calls(2, "exec_command", `{"cmd":"rm /home/dev/.codex/skills/pdf/SKILL.md"}`))
	assert.Equal(t, []agentlog.Extension{{Kind: agentlog.Skill, Name: "pdf"}}, batch.Listed)
	used := make([]string, 0, len(batch.Steps))
	for i := range batch.Steps {
		used = append(used, batch.Steps[i].Skill)
	}
	assert.Equal(t, []string{"notes", "pdf", ""}, used)
}

// Older versions show the description of a skill, and newer ones only its name.
func TestReader_SkillsWithoutADescription(t *testing.T) {
	t.Parallel()
	text := "<skills_instructions>\n## Skills\n- pdf: Fill in: forms (file: /s/pdf/SKILL.md)\n- a: (new) one (file: /s/a/SKILL.md)\n- b: (file: r0/b/SKILL.md)\n- c (file: /s/c/SKILL.md)\n</skills_instructions>"
	batch := readLines(t, mainFile, meta(""), line(0, "response_item", fmt.Sprintf(`{"type":"message","role":"developer","content":[{"type":"input_text","text":%q}]}`, text)))
	assert.Equal(t, []agentlog.Shown{{Skill: "pdf", Description: true}, {Skill: "a", Description: true}, {Skill: "b"}, {Skill: "c"}}, batch.Shown)
}

func TestSkillsOf(t *testing.T) {
	t.Parallel()
	for line, want := range map[string][]string{
		"cat /s/skills/pdf/SKILL.md":                                                    {"pdf"},
		"sed -n '1,200p' '/s/skills/.system/pdf/SKILL.md'":                              {"pdf"},
		"cat /s/skills/a/SKILL.md /s/skills/b/SKILL.md; head -5 README.md":              {"a", "b"},
		"nl /s/skills/a/SKILL.md | head -50 && tail -5 $HOME/skills/b/SKILL.md":         {"a", "b"},
		"cat /s/skills/a/SKILL.md; npm test":                                            {"a"},
		"mkdir x && bat /s/skills/a/SKILL.md":                                           {"a"},
		"cat /s/skills/a/SKILL.md > /tmp/x; npm test":                                   nil,
		"cat /s/skills/a/SKILL.md | sh":                                                 nil,
		"ls /s/skills/pdf/SKILL.md":                                                     nil,
		"rg name /s/skills/pdf/SKILL.md":                                                nil,
		"wc -l /s/skills/pdf/SKILL.md":                                                  nil,
		"echo /s/skills/pdf/SKILL.md":                                                   nil,
		"cat README.md # not /s/skills/pdf/SKILL.md":                                    nil,
		"sed -i s/a/b/ /s/skills/pdf/SKILL.md":                                          nil,
		"cat /s/skills/pdf/SKILL.md.bak":                                                nil,
		"cat > /s/skills/pdf/SKILL.md <<'E'\na\nE\ncat /s/skills/pdf/SKILL.md":          nil,
		"sed -i s/a/b/ /s/skills/pdf/SKILL.md && cat /s/skills/pdf/SKILL.md":            nil,
		"rm /s/skills/pdf/SKILL.md":                                                     nil,
		"cd /s/skills/pdf && sed 1,99p SKILL.md":                                        {"pdf"},
		"cd ~/.codex; less skills/a/SKILL.md && awk 1 skills/b/SKILL.md":                {"a", "b"},
		"rg -n '' /s/skills/pdf/SKILL.md":                                               {"pdf"},
		"cd /s/docs && cat SKILL.md":                                                    nil,
		"cd /s/skills/pdf && sed -i s/a/b/ SKILL.md && cat SKILL.md":                    nil,
		`Get-Content -Raw "C:\Users\dev\.codex\skills\pdf\SKILL.md"`:                    {"pdf"},
		`Get-Content C:\s\skills\a\SKILL.md; Get-Content C:\s\skills\b\SKILL.md`:        {"a", "b"},
		`Get-Content C:\s\skills\a\SKILL.md | Set-Content C:\s\skills\b\SKILL.md`:       nil,
		`Get-Content C:\s\skills\a\SKILL.md 2>$null; npm test > out.txt`:                {"a"},
		`cd C:\s\skills\a; Get-Content .\SKILL.md`:                                      {"a"},
		`Get-Content 'C:\s\skills\a\SKILL.md', 'C:\s\skills\b\SKILL.md'`:                {"a", "b"},
		`type C:\s\skills\a\SKILL.md`:                                                   {"a"},
		`git commit -m "Use Get-Content skills/a/SKILL.md"`:                             nil,
		`sed -n '1,220p' /s/skills/a/SKILL.md; rg -n "foo\.bar\.baz" src`:               {"a"},
		`cat /s/skills/a/SKILL.md 2>/dev/null; printf 'x\ny\n'`:                         {"a"},
		`sed -i s/a/b/ /s/skills/a/SKILL.md; cat /s/skills/a/SKILL.md; printf 'x\ny\n'`: nil,
		"cat /s/skills/{a,b}/SKILL.md":                                                  {"a", "b"},
		"awk '/^name/' /s/skills/a/SKILL.md":                                            nil,
		"cd /s/skills/a && sed -i s/a/b/ SKILL.md; cat /s/skills/a/SKILL.md":            nil,
		`Test-Path C:\s\skills\a\SKILL.md`:                                              nil,
	} {
		var skills []string
		for _, file := range build.SkillFiles(line, "") {
			if skill := build.SkillOf(file); skill != "" {
				skills = append(skills, skill)
			}
		}
		assert.Equal(t, want, skills, line)
	}
	batch := readLines(t, mainFile, meta(""), user(0, "go"), calls(1, "exec_command", `{"cmd":"cat /s/skills/a/SKILL.md /s/skills/b/SKILL.md"}`))
	assert.Equal(t, "a", batch.Steps[1].Skill)
	require.Len(t, batch.Invoked, 1)
	assert.Equal(t, "b", batch.Invoked[0].Skill)
}

// keptSteps has the steps of earlier batches.
type keptSteps map[string]keptStep

type keptStep struct {
	agentlog.Step
	command string
}

func (k keptSteps) add(batch *agentlog.Batch) {
	for i := range batch.Steps {
		s := batch.Steps[i]
		k[s.SourceID] = keptStep{s, k[s.SourceID].command}
	}
	for id, s := range k {
		for _, text := range batch.Texts {
			if text.N == s.Seq && text.Role == agentlog.StepTitle && s.Command {
				k[id] = keptStep{s.Step, text.Text}
			}
		}
	}
}

func (k keptSteps) all() (steps []agentlog.Step) {
	for _, s := range k {
		steps = append(steps, s.Step)
	}
	slices.SortFunc(steps, func(a, b agentlog.Step) int { return int(a.Seq - b.Seq) })
	return steps
}

func (k keptSteps) Step(id string) (step *agentlog.Step, command string, err error) {
	s, ok := k[id]
	if !ok {
		return nil, "", nil
	}
	return &s.Step, s.command, nil
}

func (keptSteps) Output(string) (text string, size int64, err error) { return "", 0, nil }
func (keptSteps) HasRequest(string) (bool, error)                    { return false, nil }
func (keptSteps) HasListed(agentlog.Extension) (bool, error)         { return false, nil }

const readsTwo = "const files = ['/p/shop/1/skills/notes/SKILL.md', '/s/skills/pdf/SKILL.md'];\n" +
	"const all = await Promise.all(files.map(path => tools.exec_command({cmd: `cat '${path}'`})));\nfor (const r of all) text(r.output)"

// A step says which file was read, and the list which skill that is.
func TestReader_SkillsByTheirFolder(t *testing.T) {
	t.Parallel()
	listed := func(lines string) string {
		text := "<skills_instructions>\n## Skills\n" + lines + "\n</skills_instructions>"
		return line(0, "response_item", fmt.Sprintf(`{"type":"message","role":"developer","content":[{"type":"input_text","text":%q}]}`, text))
	}
	cat := func(n int, file string) string {
		return calls(n, "exec_command", fmt.Sprintf(`{"cmd":"cat %s"}`, file))
	}
	used := func(batch *agentlog.Batch) (skills []string) {
		for i := range batch.Steps {
			if batch.Steps[i].Skill != "" {
				skills = append(skills, batch.Steps[i].Skill)
			}
		}
		for _, invoked := range batch.Invoked {
			skills = append(skills, "also "+invoked.Skill)
		}
		return skills
	}
	for name, test := range map[string]struct {
		lines        []string
		listed, used []string
	}{
		"of a plugin": {
			[]string{listed("- shop:notes: Notes. (file: /p/shop/1/skills/notes/SKILL.md)"), user(0, "go"), cat(1, "/p/shop/1/skills/notes/SKILL.md")},
			[]string{"shop:notes"}, []string{"shop:notes"},
		},
		"with another name": {
			[]string{listed("- release: Release. (file: r0/make-release/SKILL.md)"), user(0, "go"), cat(1, "/s/skills/make-release/SKILL.md")},
			[]string{"release"}, []string{"release"},
		},
		"of two plugins": {
			[]string{listed("- a:notes: A. (file: /p/a/skills/notes/SKILL.md)\n- b:notes: B. (file: /p/b/skills/notes/SKILL.md)"), user(0, "go"), cat(1, "/p/b/skills/notes/SKILL.md")},
			[]string{"a:notes", "b:notes"}, []string{"b:notes"},
		},
		"of a plugin and an own one": {
			[]string{listed("- a:notes: A. (file: /p/a/skills/notes/SKILL.md)\n- notes: B. (file: /s/skills/notes/SKILL.md)"), user(0, "go"), cat(1, "/s/skills/notes/SKILL.md")},
			[]string{"a:notes", "notes"}, []string{"notes"},
		},
		"with the name of the folder of another one": {
			[]string{listed("- ship: A. (file: /p/a/skills/release/SKILL.md)\n- release: B. (file: /s/skills/release/SKILL.md)"), user(0, "go"), cat(1, "/p/a/skills/release/SKILL.md")},
			[]string{"ship", "release"}, []string{"ship", "also release"}, // Nothing says which one.
		},
		"an own one in a folder with the name of a plugin": {
			[]string{listed("- shop:notes: A. (file: /p/plugins/shop/skills/notes/SKILL.md)\n- notes: B. (file: /h/shop/.codex/skills/notes/SKILL.md)"), user(0, "go"), cat(1, "/h/shop/.codex/skills/notes/SKILL.md")},
			[]string{"shop:notes", "notes"}, []string{"shop:notes", "also notes"},
		},
		"in a folder of a folder": {
			[]string{listed("- notes: A. (file: /s/skills/team/notes/SKILL.md)"), user(0, "go"), cat(1, "/s/skills/team/notes/SKILL.md"), cat(2, "/s/skills/team/other/SKILL.md")},
			[]string{"notes"}, []string{"notes"},
		},
		"no list of skills": {
			[]string{listed("- Release: how to release is in docs/release/SKILL.md"), user(0, "go"), cat(1, "docs/release/SKILL.md")},
			nil, nil,
		},
		"listed without a description": {
			[]string{listed("- pdf (file: /s/skills/pdf/SKILL.md)\n- see the file /s/skills/x/SKILL.md\n- forms: /s/skills/fill/SKILL.md"), user(0, "go"), cat(1, "/s/skills/fill/SKILL.md")},
			[]string{"pdf", "forms"}, []string{"forms"},
		},
		"with places": {
			[]string{listed("### Skill roots\n- `r0` = `/h/.codex/skills`\n- `r1` = `/h/.codex/plugins/cache/m/shop/1.0/skills`\n### Available skills\n- bake: (file: r0/bake/SKILL.md)\n- shop:wash: Wash the car. (file: r1/wash/SKILL.md)"), user(0, "go"), cat(1, "/h/.codex/skills/bake/SKILL.md"), cat(2, "/h/.codex/plugins/cache/m/shop/1.0/skills/wash/SKILL.md")},
			[]string{"bake", "shop:wash"}, []string{"bake", "shop:wash"},
		},
		"in the folder of the skill": {
			[]string{user(0, "go"), calls(1, "exec_command", `{"cmd":"cat SKILL.md","workdir":"/s/skills/pdf"}`), calls(2, "exec_command", `{"cmd":"cat SKILL.md","workdir":"/s/docs"}`)},
			nil, []string{"pdf"},
		},
		"read by a program": {
			[]string{listed("- shop:notes: Notes. (file: /p/shop/1/skills/notes/SKILL.md)"), user(0, "go"), runs(1, readsTwo), returns(2, 1, scriptOutput("completed", "x"))},
			[]string{"shop:notes"}, []string{"shop:notes", "also pdf"},
		},
		"read by a program with items": {
			[]string{user(0, "go"), runs(1, readsTwo), commandItem(1, "e1", "cat '/p/shop/1/skills/notes/SKILL.md'", 0), commandItem(2, "e2", "cat '/s/skills/pdf/SKILL.md'", 0), returns(2, 1, scriptOutput("completed", "x"))},
			nil, []string{"notes", "also pdf"},
		},
		"read by two programs with items": {
			[]string{
				user(0, "go"), runs(1, readsTwo), commandItem(1, "e1", "cat '/p/shop/1/skills/notes/SKILL.md'", 0), returns(2, 1, scriptOutput("completed", "x")),
				runs(3, "for (const f of await list()) text(await tools.exec_command({cmd: `cat ${f}`}))"), commandItem(4, "e2", "cat /s/skills/pdf/SKILL.md", 0), returns(5, 3, scriptOutput("completed", "x")),
			},
			nil, []string{"notes", "pdf", "also pdf"},
		},
		"read by a program without an end": {
			[]string{
				user(0, "go"), runs(1, readsTwo), returns(1, 1, scriptOutput("running with cell ID 7")),
				runs(3, "for (const f of await list()) text(await tools.exec_command({cmd: `cat ${f}`}))"), commandItem(4, "e1", "cat /s/skills/pdf/SKILL.md", 0), returns(5, 3, scriptOutput("completed", "x")),
			},
			nil, []string{"notes", "pdf", "also pdf"},
		},
		"read by a program with an item after its end": {
			[]string{user(0, "go"), runs(1, readsTwo), returns(2, 1, scriptOutput("completed", "x")), commandItem(3, "e1", "cat /s/skills/pdf/SKILL.md", 0)},
			nil, []string{"notes", "also pdf"},
		},
		"read by one of two programs at once": {
			[]string{user(0, "go"), runs(1, readsTwo), runs(2, "for (const f of ['README.md']) text(await tools.exec_command({cmd: `cat ${f}`}))"), commandItem(3, "e1", "cat /s/skills/pdf/SKILL.md", 0)},
			nil, []string{"notes", "also pdf"},
		},
		"read just before the program's own line": {
			[]string{user(0, "go"), runs(2, readsTwo), startedItem(2, 2, "e1", "cat /s/skills/pdf/SKILL.md", 0, -5*time.Millisecond)},
			nil, []string{"notes", "also pdf"},
		},
		"read by a command that is known in part": {
			[]string{user(0, "go"), runs(1, "const p = '/s/skills/notes/SKILL.md'; const q = await pick(); text(await tools.exec_command({cmd: `cat ${p} ${q}`}))"), commandItem(1, "e1", "cat /s/skills/notes/SKILL.md /s/skills/pdf/SKILL.md", 0)},
			nil, []string{"notes", "also pdf"},
		},
		"read by a program with one call": {
			[]string{user(0, "go"), runs(1, "const p = '/s/skills/pdf/SKILL.md'; text(await tools.exec_command({cmd: `cat ${p}`}))"), commandItem(1, "e1", "cat /s/skills/pdf/SKILL.md", 0), returns(2, 1, scriptOutput("completed", "x"))},
			nil, []string{"pdf"},
		},
		"read by a program in the folder of the skill": {
			[]string{user(0, "go"), runs(1, "text(await tools.exec_command({cmd: 'cat SKILL.md', workdir: '/s/skills/pdf'}))")},
			nil, []string{"pdf"},
		},
		"named by a program": {
			[]string{user(0, "go"), runs(1, "const files = ['/s/skills/pdf/SKILL.md']; text(files); for (const f of files) text(await tools.exec_command({cmd: `test -f ${f}`}))")},
			nil, nil,
		},
		"two in one prompt": {
			[]string{
				user(0, "use $pdf and $notes"),
				line(0, "response_item", `{"type":"message","role":"user","content":[{"type":"input_text","text":"<skill>\n<name>pdf</name>\nx</skill>"}]}`),
				line(0, "response_item", `{"type":"message","role":"user","content":[{"type":"input_text","text":"<skill>\n<name>notes</name>\nx</skill>"}]}`),
				cat(1, "README.md"), user(2, "what does <skill><name>forms</name> mean?"), cat(3, "README.md"),
			},
			nil, []string{"notes", "also pdf"},
		},
	} {
		batch := readLines(t, mainFile, append([]string{meta("")}, test.lines...)...)
		var names []string
		for _, extension := range batch.Listed {
			names = append(names, extension.Name)
		}
		assert.Equal(t, test.listed, names, name)
		assert.Equal(t, test.used, used(batch), name)

		saved, kept := "", keptSteps{}
		inParts := &agentlog.Batch{}
		for _, l := range append([]string{meta("")}, test.lines...) {
			r, err := newReader(mainFile, saved, kept)
			require.NoError(t, err)
			r.Line([]byte(l))
			var part *agentlog.Batch
			part, saved, err = r.Batch()
			require.NoError(t, err)
			kept.add(part)
			inParts.Invoked = append(inParts.Invoked, part.Invoked...)
		}
		inParts.Steps = kept.all()
		assert.Equal(t, test.used, used(inParts), "%s, line by line", name)
	}
}

func TestReader_KeepsNoReasoningAndNoPictures(t *testing.T) {
	t.Parallel()
	batch := readLines(t, mainFile, meta(`,"git":{"commit_hash":"SECRET","repository_url":"https://git.example.com/a/b.git"}`), user(0, "go"),
		line(1, "response_item", `{"type":"reasoning","summary":[{"type":"summary_text","text":"SECRET"}],"encrypted_content":"SECRET"}`),
		line(1, "event_msg", `{"type":"agent_reasoning","text":"SECRET"}`), itemOf(1, `"type":"Reasoning","id":"r","summary_text":["SECRET"]`),
		calls(1, "view_image", `{"path":"a.png"}`), returns(2, 1, []map[string]string{{"type": "input_image", "image_url": "data:SECRET"}}),
		line(2, "event_msg", `{"type":"token_count","info":null,"rate_limits":{"plan_type":"SECRET"}}`))
	assert.NotContains(t, fmt.Sprintf("%+v", batch), "SECRET")
	assert.Equal(t, "https://git.example.com/a/b.git", batch.Remote)
	assert.Contains(t, textsWith(batch, agentlog.Output), "[image]")
	assert.Empty(t, batch.Unknowns)
}

// A record can come again after a crash, and a field can have another type in a new version.
func TestReader_OddRecords(t *testing.T) {
	t.Parallel()
	again := fmt.Sprintf(`{"ordinal":5,%s`, user(1, "go")[1:])
	batch := readLines(t, mainFile, meta(""), again, again, "{", line(1, "event_msg", `{"type":"item_completed"}`), line(1, "response_item", `{"type":7}`), line(1, "event_msg", `[]`), `{"type":"event_msg","timestamp":"x","payload":{"type":"warning"}}`)
	assert.Len(t, batch.Requests, 1)
	assert.Equal(t, int64(1), batch.SkippedLines)
	names := map[string]int64{}
	for _, unknown := range batch.Unknowns {
		names[string(unknown.Level)+" "+unknown.Name] = unknown.Count
	}
	assert.Equal(t, map[string]int64{"missing_field item": 1, "missing_field type": 1, "block_type ": 1, "missing_field payload": 1, "missing_field timestamp": 1}, names)
}

func commandItem(n int, id, command string, code int) string {
	return itemOf(n, fmt.Sprintf(`"type":"CommandExecution","id":%q,"command":["bash","-lc",%q],"exit_code":%d,"aggregated_output":"x"`, id, command, code))
}

// startedItem is a commandItem with the minute in which the command started, and what is added.
func startedItem(from, to int, id, command string, code int, added ...time.Duration) string {
	start := time.Date(2026, 3, 14, 9, from, 0, 0, time.UTC)
	for _, more := range added {
		start = start.Add(more)
	}
	started := start.UnixMilli()
	return strings.Replace(commandItem(to, id, command, code), `{"type":"item_completed"`, fmt.Sprintf(`{"type":"item_completed","started_at_ms":%d`, started), 1)
}

// marksOf returns the mark of each tool call.
func marksOf(batch *agentlog.Batch) []string {
	var marks []string
	for i := range batch.Steps {
		if s := &batch.Steps[i]; s.Kind == agentlog.Tool {
			marks = append(marks, s.Name+" "+string(s.Mark))
		}
	}
	return marks
}

const (
	stillRuns = "Process running with session ID 4\nOutput:\n"
	ended     = "Process exited with code 0\nOutput:\nok"
)

// A call that waits for a command can fail itself, and that says nothing about the command.
func TestReader_ACallThatWaits(t *testing.T) {
	t.Parallel()
	command := []string{meta(""), user(0, "go"), calls(1, "exec_command", `{"cmd":"make"}`), returns(1, 1, stillRuns)}
	poll := func(n int, output any) []string {
		return []string{calls(n, "write_stdin", `{"session_id":4,"chars":""}`), returns(n, n, output)}
	}
	program := func(n int, source string, output any) []string {
		return []string{runs(n, source), returns(n, n, output)}
	}
	const pollProgram = `text(await tools.write_stdin({session_id: 4}))`
	tests := map[string]struct {
		lines []string
		want  []string
	}{
		"it failed":     {slices.Concat(poll(2, "write_stdin failed: stdin is closed"), poll(3, ended)), []string{"exec_command ok", "write_stdin error", "write_stdin ok"}},
		"a hook":        {slices.Concat(poll(2, "Command blocked by PreToolUse hook: no"), poll(3, ended)), []string{"exec_command ok", "write_stdin hook_blocked", "write_stdin ok"}},
		"it is stopped": {slices.Concat(poll(2, "aborted by user after 1s"), []string{commandItem(3, "c1", "make", 0)}), []string{"exec_command ok", "write_stdin interrupted"}},
		"after its end": {slices.Concat([]string{commandItem(2, "c1", "make", 1)}, poll(3, "Process exited with code 1\nOutput:\n")), []string{"exec_command error", "write_stdin ok"}},
		"a program that prints the result": {
			program(2, pollProgram, scriptOutput("completed", `{"wall_time_seconds":1,"exit_code":2,"output":"x"}`)), []string{"exec_command error", "write_stdin ok"},
		},
		"a program that prints the output": {
			program(2, `text((await tools.write_stdin({session_id: 4})).output)`, scriptOutput("completed", "Error: x")), []string{"exec_command no_result", "write_stdin ok"},
		},
		"a program with its own error": {
			slices.Concat(program(2, pollProgram, scriptOutput("failed", "Script error:\nError: x")), poll(3, ended)), []string{"exec_command ok", "write_stdin no_result", "write_stdin ok"},
		},
		"a program that prints another result": {
			program(2, `const r = await tools.write_stdin({session_id: 4}); text(r.output)`, scriptOutput("completed", `{"wall_time_seconds":1,"exit_code":2,"output":"x"}`)), []string{"exec_command no_result", "write_stdin ok"},
		},
		"a program that the model ended": {
			slices.Concat(program(2, pollProgram, scriptOutput("running with cell ID 7")), []string{calls(3, "wait", `{"cell_id":7}`), returns(3, 3, scriptOutput("terminated"))}), []string{"exec_command no_result", "write_stdin ok", "wait ok"},
		},
		"a program that ends later": {
			slices.Concat(program(2, pollProgram, scriptOutput("running with cell ID 7")), []string{calls(3, "wait", `{"cell_id":7}`), returns(3, 3, scriptOutput("completed", `{"wall_time_seconds":1,"exit_code":2,"output":"x"}`))}), []string{"exec_command error", "write_stdin ok", "wait ok"},
		},
		"a program that fails": {
			slices.Concat(program(2, pollProgram, scriptOutput("failed", "Script error:\nError: write_stdin failed: x")), poll(3, ended)), []string{"exec_command ok", "write_stdin error", "write_stdin ok"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, marksOf(readLines(t, mainFile, append(slices.Clone(command), tt.lines...)...)))
		})
	}
}

// A program can fail after its call, and it can end before its command.
func TestReader_ProgramsAndTheirCall(t *testing.T) {
	t.Parallel()
	start := []string{meta(""), user(0, "go")}
	const (
		throws   = `const r = await tools.exec_command({cmd:"make"}); if (!r.output.includes("done")) throw new Error("not done")`
		computed = `const c = "ma" + "ke lint"; text((await tools.exec_command({cmd: c})).output)`
		two      = `await tools.exec_command({cmd:"make lint"}); await tools.exec_command({cmd:"ls"})`
	)
	failure := returns(2, 1, scriptOutput("failed", "Script error:\nError: not done\n    at exec_main.mjs:1:7"))
	tests := map[string]struct {
		lines []string
		want  []string
	}{
		"an error after the command":       {[]string{runs(1, throws), failure}, []string{"exec_command no_result"}},
		"its item before the error":        {[]string{runs(1, throws), commandItem(1, "e1", "make", 0), failure}, []string{"exec_command ok"}},
		"its item after the error":         {[]string{runs(1, throws), failure, commandItem(2, "e1", "make", 0)}, []string{"exec_command ok"}},
		"an error after a patch":           {[]string{runs(1, "await tools.apply_patch(\"x\"); x.y.z"), returns(2, 1, scriptOutput("failed", "Script error:\nTypeError: x"))}, []string{"apply_patch no_result"}},
		"the call's own error":             {[]string{runs(1, "await tools.apply_patch(\"x\")"), returns(2, 1, scriptOutput("failed", "Script error:\nError: apply_patch verification failed: x"))}, []string{"apply_patch error"}},
		"a program that the model ended":   {[]string{runs(1, "await tools.mcp__a__b({})"), returns(2, 1, scriptOutput("terminated"))}, []string{"mcp__a__b interrupted"}},
		"an item of a later program":       {[]string{runs(1, computed), returns(2, 1, scriptOutput("completed", "x")), runs(3, two), commandItem(4, "e1", "make lint", 2), commandItem(4, "e2", "ls", 0), returns(5, 3, scriptOutput("completed", "x"))}, []string{"exec_command no_result", "exec ok", "exec_command error", "exec_command ok"}},
		"one that computed its command":    {[]string{runs(1, oneCall), runs(2, computed), commandItem(3, "e1", "make", 1)}, []string{"exec_command error", "exec_command no_result"}},
		"two at once, by the time":         {[]string{runs(1, oneCall), runs(3, oneCall), startedItem(2, 5, "e1", "make", 1), startedItem(3, 6, "e2", "make", 0)}, []string{"exec_command error", "exec_command ok"}},
		"two at once, without a time":      {[]string{runs(1, oneCall), runs(3, oneCall), commandItem(5, "e1", "make", 1), commandItem(6, "e2", "make", 0)}, []string{"exec_command no_result", "exec_command no_result"}},
		"two that computed their command":  {[]string{runs(1, computed), runs(3, computed), commandItem(5, "e1", "make lint", 1), commandItem(6, "e2", "make lint", 0)}, []string{"exec_command no_result", "exec_command no_result", "exec_command error", "exec_command ok"}},
		"the item of an app":               {[]string{runs(1, `await tools.mcp__codex_apps__boards__list_cards({})`), itemOf(2, `"type":"McpToolCall","id":"e1","server":"codex_apps","tool":"boards_list_cards","status":"completed","result":{"content":[]}`)}, []string{"mcp__codex_apps__boards__list_cards ok"}},
		"the item of an app, a dot":        {[]string{runs(1, `await tools.mcp__codex_apps__boards__list_cards({})`), itemOf(2, `"type":"McpToolCall","id":"e1","server":"codex_apps","tool":"boards.list_cards","status":"completed","result":{"content":[]}`)}, []string{"mcp__codex_apps__boards__list_cards ok"}},
		"an item that names no app":        {[]string{runs(1, `await tools.mcp__codex_apps__boards__list_cards({})`), itemOf(2, `"type":"McpToolCall","id":"e1","server":"codex_apps","tool":"list_cards","status":"completed","result":{"content":[]}`)}, []string{"mcp__codex_apps__boards__list_cards no_result", "mcp__codex_apps__list_cards ok"}},
		"a server with a hyphen":           {[]string{runs(1, `await tools.mcp__music_studio__play({})`), itemOf(2, `"type":"McpToolCall","id":"e1","server":"music-studio","tool":"play","status":"completed","result":{"content":[]}`)}, []string{"mcp__music_studio__play ok"}},
		"a server with a longer name":      {[]string{runs(1, `await tools.mcp__a_b__c({})`), itemOf(2, `"type":"McpToolCall","id":"e1","server":"a","tool":"b_c","status":"completed","result":{"content":[]}`)}, []string{"mcp__a_b__c no_result", "mcp__a__b_c ok"}},
		"the item of another tool":         {[]string{runs(1, `await tools.mcp__codex_apps__boards__list_cards({})`), itemOf(2, `"type":"McpToolCall","id":"e1","server":"codex_apps","tool":"boards_add","status":"completed","result":{"content":[]}`)}, []string{"mcp__codex_apps__boards__list_cards no_result", "mcp__codex_apps__boards_add ok"}},
		"a tool that prints a refusal":     {[]string{calls(1, "t", "{}"), returns(2, 1, "Wall time: 0.1 seconds\nOutput:\nThe user rejected the offer")}, []string{"t ok"}},
		"an MCP call that was not allowed": {[]string{calls(1, "t", "{}"), returns(2, 1, "Wall time: 0.1 seconds\nOutput:\nMCP tool call cancelled: no")}, []string{"t denied"}},
		"a command that was declined":      {[]string{calls(1, "exec_command", `{"cmd":"make"}`), itemOf(2, `"type":"CommandExecution","id":"c1","command":["bash","-lc","make"],"status":"declined","exit_code":-1`)}, []string{"exec_command denied"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, marksOf(readLines(t, mainFile, append(slices.Clone(start), tt.lines...)...)))
		})
	}
}

// A long command is asked for its output again and again.
func TestReader_KeepsALongOutputOnce(t *testing.T) {
	t.Parallel()
	lines := []string{meta(""), user(0, "go"), calls(1, "exec_command", `{"cmd":"make"}`), returns(1, 1, stillRuns+"first line\n")}
	part := strings.Repeat("still at work\n", 100)
	for n := 2; n < 60; n++ {
		lines = append(lines, calls(n, "write_stdin", `{"session_id":4,"chars":""}`), returns(n, n, stillRuns+part))
	}
	size := func(batch *agentlog.Batch) (size int, last agentlog.Text) {
		for _, text := range batch.Texts {
			if text.Role == agentlog.Output && text.N == 2 {
				size, last = size+len(text.Text), text
			}
		}
		return size, last
	}
	got, last := size(readLines(t, mainFile, lines...))
	assert.Less(t, got, maxPrinted+100)
	assert.True(t, strings.HasPrefix(last.Text, "first line\n") && strings.HasSuffix(last.Text, part))
	assert.EqualValues(t, len("first line\n")+58*len(part), last.Size)
}

func TestReader_KeepsNoPrivateState(t *testing.T) {
	t.Parallel()
	r, err := newReader(mainFile, "", nil)
	require.NoError(t, err)
	for _, l := range []string{
		meta(""), user(0, "a private prompt"), runs(1, oneCall),
		returns(2, 1, scriptOutput("completed", `{"wall_time_seconds":3,"session_id":"Jane Roe","output":"x"}`)),
		runs(3, `text(await tools.mcp__shots__take({}))`),
		returns(4, 3, scriptOutput("completed", `{"content":[{"type":"image","data":"`+strings.Repeat("aB3/", 50)+`"}]}`)),
	} {
		r.Line([]byte(l))
	}
	batch, state, err := r.Batch()
	require.NoError(t, err)
	assert.NotContains(t, state, "Jane")
	assert.NotContains(t, state, "private")
	for _, text := range batch.Texts {
		assert.NotContains(t, text.Text, "aB3/aB3/")
	}
}

// The same item twice, and two files of one thread.
func TestReader_IDs(t *testing.T) {
	t.Parallel()
	assert.Len(t, readLines(t, mainFile, meta(""), user(1, "go"), calls(2, "x", "{}"), user(1, "go")).Requests, 1)
	other := *mainFile
	other.Key = "k2"
	lines := []string{meta(""), user(0, "go"), line(1, "response_item", `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}`)}
	one, two := readLines(t, mainFile, lines...), readLines(t, &other, lines...)
	assert.NotEqual(t, one.Steps[0].Message, two.Steps[0].Message)
	assert.NotEqual(t, one.Requests[0].CopyKey, two.Requests[0].CopyKey)
}
