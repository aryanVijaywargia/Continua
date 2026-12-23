package samplekit

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

const (
	directModel  = "gpt-5.5"
	programModel = "gpt-6.2-sol"

	oldCodex = "0.115.0"
	newCodex = "0.179.0"
)

// thread writes one history file of Codex and, at the same time, its part of the answer
// sheet. The record shapes are those that Codex writes with a made-up model; all content is
// invented.
type thread struct {
	id      string
	file    string
	folder  string
	branch  string
	version string
	model   string
	// originator is the program that started the thread.
	originator string
	clock      time.Time

	lines [][]byte
	run   *Run
	// spent is the running total of the thread.
	spent Tokens
	turn  string
	ids   int
}

// timedID returns an id that starts with its time, as those of threads and turns do.
func timedID(at time.Time, seed string) string {
	sum := sha256.Sum256([]byte(seed))
	h := fmt.Sprintf("%012x7%s8%s", at.UnixMilli(), hex.EncodeToString(sum[:])[:3], hex.EncodeToString(sum[:])[3:18])
	return strings.Join([]string{h[:8], h[8:12], h[12:16], h[16:20], h[20:]}, "-")
}

// codexThread starts a history file of Codex whose first record is before the end of the kit.
// about has the fields of the first record that are special.
func (b *builder) codexThread(scenario, folder, version, model string, before time.Duration, about record) *thread {
	at := b.end.Add(-before)
	id := timedID(at, "thread "+scenario)
	t := &thread{
		id: id, file: codexFile(at, id), folder: folder, branch: "main", version: version, model: model,
		originator: "codex-tui", clock: at,
	}
	t.meta(about)
	return t
}

func codexFile(at time.Time, id string) string {
	at = at.UTC()
	return path.Join("codex/sessions", at.Format("2006/01/02"), "rollout-"+at.Format("2006-01-02T15-04-05")+"-"+id+".jsonl")
}

// codexSession starts the main file of a session.
func (b *builder) codexSession(scenario, folder, version, model string, before time.Duration, about record) (*Session, *thread) {
	t := b.codexThread(scenario, folder, version, model, before, about)
	s := &Session{Scenario: scenario, ID: t.id, File: t.file, Folder: folder, Branch: t.branch, Version: version}
	t.run = &s.Main
	b.answers.Sessions = append(b.answers.Sessions, s)
	return s, t
}

func (b *builder) addThread(t *thread) {
	b.files = append(b.files, file{path: t.file, data: bytes.Join(t.lines, nil)})
}

// pack compresses the file of a session, as Codex does with one that nobody goes on with.
func (b *builder) pack(s *Session) {
	i := slices.IndexFunc(b.files, func(f file) bool { return f.path == s.File })
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		panic(fmt.Sprintf("samplekit: compress a file: %v", err))
	}
	s.File += ".zst"
	b.files[i] = file{path: s.File, data: encoder.EncodeAll(b.files[i].data, nil)}
}

func (t *thread) old() bool { return t.version == oldCodex }

func (t *thread) wait(d time.Duration) { t.clock = t.clock.Add(d) }

func (t *thread) nextID(prefix string) string {
	t.ids++
	return shortIDOf(prefix, fmt.Sprintf("%s#%d", t.id, t.ids))
}

func (t *thread) line(kind string, payload record) {
	r := record{"timestamp": stamp(t.clock), "type": kind, "payload": payload}
	if !t.old() {
		r["ordinal"] = len(t.lines)
	}
	t.lines = append(t.lines, encode(r))
}

func (t *thread) event(kind string, fields record) {
	fields["type"] = kind
	t.line("event_msg", fields)
}

func (t *thread) response(kind string, fields record) {
	fields["type"] = kind
	t.line("response_item", fields)
}

func (t *thread) item(kind, id string, from time.Time, fields record) {
	fields["type"], fields["id"] = kind, id
	t.event("item_completed", record{
		"thread_id": t.id, "turn_id": t.turn, "item": fields, "started_at_ms": from.UnixMilli(), "completed_at_ms": t.clock.UnixMilli(),
	})
}

func (t *thread) meta(about record) {
	payload := record{
		"id": t.id, "timestamp": stamp(t.clock), "cwd": t.folder, "originator": t.originator, "cli_version": t.version,
		"source": "cli", "thread_source": "user", "model_provider": "openai",
		"base_instructions": record{"text": "You are a coding agent."},
		"git":               record{"branch": t.branch, "repository_url": codexRemotes + path.Base(t.folder) + ".git"},
	}
	for key, value := range about {
		payload[key] = value
	}
	t.line("session_meta", payload)
}

// Texts in the files of Codex that Continua must not store.
const (
	codexThought = "The person wants a small change, so I keep the plan short."
	codexSealed  = "c2FtcGxla2l0LXNlYWxlZC1yZWFzb25pbmc="
	codexPlan    = "sample-plan-harbor"
	// Each folder has its own address, or the import would join them.
	codexRemotes = "https://git.example.com/sample-owner/"
)

// begin starts a turn of the model.
func (t *thread) begin() {
	if t.run != nil && len(t.run.Requests) > 0 {
		t.wait(time.Minute)
	}
	t.turn = timedID(t.clock, fmt.Sprintf("%s turn %d", t.id, len(t.lines)))
	t.event("task_started", record{"turn_id": t.turn, "started_at": t.clock.Unix(), "model_context_window": 258_400})
	t.line("turn_context", record{"turn_id": t.turn, "cwd": t.folder, "model": t.model, "approval_policy": "on-request"})
	if len(t.run.Requests) == 0 {
		t.userText("<environment_context>\n  <cwd>" + t.folder + "</cwd>\n</environment_context>")
	}
}

// userText adds a message in the name of the user, which can be from Codex.
func (t *thread) userText(text string) {
	t.response("message", record{"role": "user", "content": []any{record{"type": "input_text", "text": text}}})
}

// prompt starts a turn with a prompt.
func (t *thread) prompt(text string) {
	t.begin()
	t.userText(text)
	id := "prompt:" + strconv.Itoa(len(t.run.Requests)+1)
	if t.old() {
		t.event("user_message", record{"message": text, "images": []any{}})
	} else {
		id = t.nextID("item_")
		t.item("UserMessage", id, t.clock, record{"content": []any{record{"type": "text", "text": text}}})
	}
	t.run.Requests = append(t.run.Requests, Request{RecordID: id, Prompt: text, At: t.clock})
}

// codexCall is one tool call of an answer of Codex.
type codexCall struct {
	name, namespace string
	args            record
	// program makes it a call of the tool exec with this source.
	program string
	// output is what the model gets: a text, or a list of parts.
	output any
	// item is the record of what Codex did, with its type.
	item record
	took time.Duration
	mark string
	// tool is the name of the step when it is not name.
	tool  string
	check *Check
	// steps has the steps of a program that made several calls.
	steps []Step
}

// answer adds one answer with its tokens, and then the results of its calls, one after the
// other. It moves the clock past the last result.
func (t *thread) answer(text string, tokens Tokens, calls ...codexCall) {
	t.wait(4 * time.Second)
	t.think()
	number := strconv.Itoa(len(t.run.Steps) + 1)
	id := ""
	if text != "" {
		message := record{"role": "assistant", "content": []any{record{"type": "output_text", "text": text}}}
		if t.old() { // Without an id the reader numbers the answer.
			id = number
			t.event("agent_message", record{"message": text})
		} else {
			id = t.nextID("msg_")
			message["id"] = id
			t.item("AgentMessage", id, t.clock, record{"content": []any{record{"type": "Text", "text": text}}})
		}
		t.response("message", message)
	}
	started := t.clock
	callIDs := make([]string, len(calls))
	for i := range calls {
		callIDs[i] = t.nextID("call_")
		calls[i].write(t, callIDs[i])
	}
	if id == "" { // An answer without a text is named by its first call.
		id = "answer:" + callIDs[0]
	}
	t.run.Steps = append(t.run.Steps, Step{SourceID: id, Kind: KindAnswer, Name: t.model, At: started, Tokens: tokens})
	t.usage(tokens)
	for i := range calls {
		calls[i].finish(t, callIDs[i], started)
	}
	t.count(tokens)
	t.endRequest()
}

func (t *thread) endRequest() {
	if n := len(t.run.Requests); n > 0 {
		t.run.Requests[n-1].Length = t.clock.Sub(t.run.Requests[n-1].At)
	}
}

func (t *thread) think() {
	if t.old() {
		t.event("agent_reasoning", record{"text": codexThought})
	}
	t.response("reasoning", record{
		"summary": []any{record{"type": "summary_text", "text": codexThought}}, "content": nil, "encrypted_content": codexSealed,
	})
}

func codexUsage(tokens Tokens) record {
	input := tokens.Input + tokens.CacheWrite + tokens.CacheRead
	return record{
		"input_tokens": input, "cached_input_tokens": tokens.CacheRead, "cache_write_input_tokens": tokens.CacheWrite,
		"output_tokens": tokens.Output, "reasoning_output_tokens": tokens.Output / 2, "total_tokens": input + tokens.Output,
	}
}

// usage adds the record of the tokens of one answer. The first versions have only the counts.
func (t *thread) usage(tokens Tokens) {
	t.spent = t.spent.Add(tokens)
	if t.old() {
		t.count(tokens)
		return
	}
	t.line("token_usage_record", record{
		"thread_id": t.id, "turn_id": t.turn, "response_id": t.nextID("resp_"), "model": t.model, "usage": codexUsage(tokens),
	})
}

// count adds the running total, which comes several times.
func (t *thread) count(last Tokens) {
	t.event("token_count", record{
		"info":        record{"total_token_usage": codexUsage(t.spent), "last_token_usage": codexUsage(last)},
		"rate_limits": record{"limit_id": "codex", "plan_type": codexPlan},
	})
}

func (c *codexCall) write(t *thread, id string) {
	if c.program != "" {
		t.response("custom_tool_call", record{"call_id": id, "name": "exec", "input": c.program})
		return
	}
	args, err := json.Marshal(c.args)
	if err != nil {
		panic(fmt.Sprintf("samplekit: encode arguments: %v", err))
	}
	fields := record{"call_id": id, "name": c.name, "arguments": string(args)}
	if c.namespace != "" {
		fields["namespace"] = c.namespace
	}
	t.response("function_call", fields)
}

func (c *codexCall) finish(t *thread, id string, started time.Time) {
	step := Step{SourceID: id, Kind: KindTool, Name: cmp.Or(c.tool, c.name), At: started, Mark: cmp.Or(c.mark, "ok"), Check: c.check}
	if c.output == nil && c.item == nil {
		t.run.Steps = append(t.run.Steps, step)
		return
	}
	t.wait(c.took)
	step.HasResult, step.Took = true, t.clock.Sub(started)
	t.run.Steps = append(t.run.Steps, step)
	if c.item != nil && !t.old() {
		itemID := id
		if c.program != "" {
			itemID = t.nextID("exec-")
		}
		t.item(c.item["type"].(string), itemID, started, c.item)
	}
	for i := range c.steps {
		s := c.steps[i]
		s.SourceID, s.At, s.HasResult, s.Took = t.nextID("exec-"), started, true, t.clock.Sub(started)
		t.run.Steps = append(t.run.Steps, s)
		t.item("CommandExecution", s.SourceID, started, record{
			"command": []string{"/bin/bash", "-lc", "sort names.txt"}, "source": "unified_exec_startup", "status": "completed",
			"aggregated_output": "a\nb\n", "exit_code": 0,
		})
	}
	kind := "function_call_output"
	if c.program != "" {
		kind = "custom_tool_call_output"
	}
	t.response(kind, record{"call_id": id, "output": c.output})
}

// shellItem is what Codex notes about a command that ended.
func shellItem(command, output string, code int) record {
	status := "completed"
	if code != 0 {
		status = "failed"
	}
	return record{
		"type": "CommandExecution", "command": []string{"/bin/bash", "-lc", command}, "source": "unified_exec_startup",
		"status": status, "aggregated_output": output, "exit_code": code,
	}
}

func resultText(output string, code int) string {
	return fmt.Sprintf("Chunk ID: 4c56ae\nWall time: 0.1409 seconds\nProcess exited with code %d\nOriginal token count: 25\nOutput:\n%s", code, output)
}

// shellCall is a command that the model runs with a call of its own.
func shellCall(command, output string, code int, check *Check) codexCall {
	c := codexCall{
		name: "exec_command", args: record{"cmd": command}, output: resultText(output, code), item: shellItem(command, output, code),
		took: checkTook, check: check,
	}
	if code != 0 {
		c.mark = "error"
	}
	return c
}

// scriptOutput is the output of a program, which says nothing about its commands.
func scriptOutput(status string, texts ...string) []any {
	parts := make([]any, 0, 1+len(texts))
	parts = append(parts, record{"type": "input_text", "text": "Script " + status + "\nWall time 1.5 seconds\nOutput:\n"})
	for _, text := range texts {
		parts = append(parts, record{"type": "input_text", "text": text})
	}
	return parts
}

// programCall is a command that the model runs from a program.
func programCall(command, output string, code int, check *Check) codexCall {
	quoted, err := json.Marshal(command)
	if err != nil {
		panic(fmt.Sprintf("samplekit: quote a command: %v", err))
	}
	c := shellCall(command, output, code, check)
	c.tool, c.program = c.name, "const r = await tools.exec_command({cmd:"+string(quoted)+"}); text(r.output)"
	c.output = scriptOutput("completed", output)
	return c
}

func buildCodex(options Options, advanced bool) *builder {
	b := &builder{end: options.End, advanced: advanced, answers: &Answers{
		MustNotStore:  []string{codexThought, codexSealed, codexPlan, codexRemotes},
		MustNotReport: []string{"sample-folder-harbor"},
	}}
	if b.end.IsZero() {
		b.end = DefaultEnd
	}
	b.codexDirect()
	b.codexPrograms()
	b.codexOld()
	b.codexForks()
	b.codexSubagents()
	b.codexMarks()
	b.codexGrows()
	b.codexOther()
	return b
}

func codexGoTest() (failed, passed string) {
	return checkOutputs[0].failed + "\n", checkOutputs[0].passed + "\n"
}

func (b *builder) codexDirect() {
	s, t := b.codexSession("Codex: calls of the model's own", shopFolder, newCodex, directModel, 26*time.Hour, nil)
	s.Title = "Round the prices, and use the notes skill."
	failed, passed := codexGoTest()
	t.response("message", record{"role": "developer", "content": []any{record{"type": "input_text", "text": "<skills_instructions>\n## Skills\n" +
		"- release-notes: Write release notes (file: /home/dev/.codex/skills/release-notes/SKILL.md)\n" +
		"- sql-review: Review a migration (file: /home/dev/.codex/skills/sql-review/SKILL.md)\n</skills_instructions>"}}})
	t.line("world_state", record{"full": true, "state": record{"tools": record{"mcp__tracker": record{"hash": "1"}, "mcp__calendar": record{"hash": "2"}}}})
	t.prompt(s.Title)
	t.answer("I run the tests first.", tokens(2_000, 400, 9_000, 210),
		shellCall("go test ./... 2>&1 | tail -20", failed, 0, &Check{Tool: "go test", Verdict: "failed", Unmarked: true, FeedsPipe: true}))
	t.answer("", tokens(500, 100, 11_000, 60), shellCall("go test ./...", failed, 1, &Check{Tool: "go test", Verdict: "failed"}))
	patch := "*** Begin Patch\n*** Update File: price.go\n@@\n-return p\n+return round(p)\n*** End Patch"
	t.answer("", tokens(400, 100, 11_500, 90), codexCall{
		name: "apply_patch", program: "", args: record{"input": patch}, output: "Success. Updated the following files:\nM price.go\n", took: 40 * time.Millisecond,
		item: record{"type": "FileChange", "status": "completed", "stdout": "Success. Updated the following files:\nM price.go\n", "changes": record{shopFolder + "/price.go": record{"type": "update"}}},
	})
	t.answer("", tokens(300, 100, 12_000, 50), shellCall("go test ./...", passed, 0, &Check{Tool: "go test", Verdict: "passed"}))
	t.answer("", tokens(300, 0, 12_100, 40),
		shellCall("cat /home/dev/.codex/skills/release-notes/SKILL.md", "Group the commits.\n", 0, nil),
		codexCall{
			name: "get_issue", namespace: "mcp__tracker", tool: "mcp__tracker__get_issue", args: record{"id": 12}, took: 400 * time.Millisecond,
			output: []any{record{"type": "input_text", "text": "Wall time: 0.4000 seconds\nOutput:"}, record{"type": "input_text", "text": "Issue 12: prices have three digits"}},
			item:   record{"type": "McpToolCall", "server": "tracker", "tool": "get_issue", "status": "completed", "result": record{"content": []any{record{"type": "text", "text": "Issue 12: prices have three digits"}}}},
		})
	t.answer("The prices are rounded.", tokens(200, 0, 12_500, 30))
	t.event("task_complete", record{"turn_id": t.turn, "last_agent_message": "The prices are rounded."})
	// The person names a skill, and Codex adds its text in their name.
	t.prompt("Look at the last migration with $sql-review.")
	t.userText("<skill>\n<name>sql-review</name>\n<path>/home/dev/.codex/skills/sql-review/SKILL.md</path>\nLook for locks.\n</skill>")
	t.answer("The migration is safe.", tokens(900, 0, 12_600, 25))
	b.addThread(t)
	b.answers.Extensions = []Extension{
		{Kind: "mcp_server", Name: "calendar", ListedSessions: 1},
		{Kind: "mcp_server", Name: "tracker", ListedSessions: 1, UsedSessions: 1, Uses: 1},
		{Kind: "skill", Name: "release-notes", ListedSessions: 1, UsedSessions: 1, Uses: 1},
		{Kind: "skill", Name: "sql-review", ListedSessions: 1, UsedSessions: 1, Uses: 1},
	}
}

func (b *builder) codexPrograms() {
	s, t := b.codexSession("Codex: calls in programs", parserFolder, newCodex, programModel, 5*time.Hour, nil)
	s.Title, s.Facts = "Make the parser faster.", []string{"compacted"}
	failed, _ := codexGoTest()
	t.prompt(s.Title)
	t.answer("I look at the tests.", tokens(3_000, 500, 20_000, 300),
		programCall("go test ./... | tail -20", failed, 0, &Check{Tool: "go test", Verdict: "failed", Unmarked: true, FeedsPipe: true}))
	t.answer("", tokens(500, 100, 21_000, 80), programCall("go test ./...", failed, 1, &Check{Tool: "go test", Verdict: "failed"}))
	t.answer("", tokens(500, 100, 21_500, 80), codexCall{
		program: "const all = await Promise.all([tools.exec_command({cmd:\"sort names.txt\"}), tools.exec_command({cmd:\"sort names.txt\"})]); text(all.length)",
		tool:    "exec", output: scriptOutput("completed", "2"), item: nil, took: time.Second,
		steps: []Step{{Kind: KindTool, Name: "exec_command", Mark: "ok"}, {Kind: KindTool, Name: "exec_command", Mark: "ok"}},
	})
	t.answer("", tokens(500, 100, 21_500, 80), codexCall{
		program: "text(missing.value)", tool: "exec", mark: "error", took: 20 * time.Millisecond,
		output: scriptOutput("failed", "Script error:\nTypeError: missing is not defined"),
	})
	t.wait(time.Second)
	t.line("compacted", record{"message": "Summary of the work so far.", "window_id": 2})
	t.run.Steps = append(t.run.Steps, Step{SourceID: "compaction:2", Kind: KindCompaction, Name: "", At: t.clock})
	t.answer("The parser is faster.", tokens(4_000, 0, 0, 60))
	b.addThread(t)
}

func (b *builder) codexOld() {
	s, t := b.codexSession("Codex: an old version", weatherFolder, oldCodex, directModel, 9*24*time.Hour, nil)
	s.Title = "Build the kiosk."
	t.prompt(s.Title)
	t.answer("I start the build.", tokens(1_000, 0, 4_000, 100), codexCall{
		name: "exec_command", args: record{"cmd": "npm run build"}, took: 10 * time.Second,
		output: "Chunk ID: 1\nWall time: 10.0000 seconds\nProcess running with session ID 7\nOutput:\nbundling\n",
	})
	// The command ends in the output of the call that waits for it.
	t.answer("", tokens(200, 0, 5_000, 20), codexCall{
		name: "write_stdin", args: record{"session_id": 7, "chars": ""}, took: 20 * time.Second,
		output: "Chunk ID: 2\nWall time: 20.0000 seconds\nProcess exited with code 0\nOutput:\ndone\n",
	})
	s.Main.Steps[1].Took = t.clock.Sub(s.Main.Steps[1].At)
	t.answer("The kiosk is built.", tokens(100, 0, 5_200, 15))
	b.addThread(t)
	b.pack(s)
}

func (b *builder) codexForks() {
	s, t := b.codexSession("Codex: a session with two forks", shopFolder, newCodex, directModel, 30*time.Hour, nil)
	s.Title = "Which database does the shop use?"
	t.prompt(s.Title)
	t.answer("It uses SQLite.", tokens(900, 0, 3_000, 12))
	b.addThread(t)

	copied, c := b.codexSession("Codex: a fork with a copy", shopFolder, newCodex, directModel, 28*time.Hour, record{"forked_from_id": t.id})
	copied.Title, copied.ContinuedFrom = "Move it to Postgres.", s.ID
	for _, line := range t.lines {
		var r record
		if err := json.Unmarshal(line, &r); err != nil {
			panic(fmt.Sprintf("samplekit: copy a record: %v", err))
		}
		c.line(r["type"].(string), r["payload"].(record))
	}
	c.prompt(copied.Title)
	c.answer("It is on Postgres now.", tokens(1_100, 0, 3_500, 18))
	b.addThread(c)

	linked, l := b.codexSession("Codex: a fork without a copy", shopFolder, newCodex, directModel, 27*time.Hour,
		record{"forked_from_id": t.id, "history_base": record{"thread_id": t.id}})
	linked.Title, linked.ContinuedFrom = "Keep SQLite and add an index.", s.ID
	l.prompt(linked.Title)
	l.answer("The index is there.", tokens(1_000, 0, 3_500, 14))
	b.addThread(l)
}

func (b *builder) codexSubagents() {
	s, t := b.codexSession("Codex: subagents", parserFolder, newCodex, programModel, 50*time.Hour, nil)
	s.Title, s.Facts = "Look for dead code with two agents.", []string{"subagent_output"}
	t.prompt(s.Title)
	copies := len(t.lines)
	first := b.codexThread("a Codex subagent with a name", parserFolder, newCodex, programModel, 50*time.Hour-time.Second, record{
		"parent_thread_id": t.id, "source": record{"subagent": record{"thread_spawn": record{"parent_thread_id": t.id, "agent_path": "/root/look_around"}}},
		"forked_from_id": t.id, "subagent_history_start_ordinal": copies + 1, "thread_source": "subagent",
	})
	second := b.codexThread("a Codex subagent with a role", parserFolder, newCodex, programModel, 50*time.Hour-2*time.Second, record{
		"parent_thread_id": t.id, "source": record{"subagent": record{"thread_spawn": record{"parent_thread_id": t.id, "agent_role": "explorer"}}},
		"thread_source": "subagent",
	})
	t.answer("", tokens(3_000, 0, 9_000, 90),
		codexCall{
			name: "spawn_agent", namespace: "collaboration", args: record{"task_name": "look_around", "message": "Look for functions that nothing calls."}, took: 50 * time.Millisecond,
			output: `{"task_name":"/root/look_around"}`,
			item:   record{"type": "SubAgentActivity", "agent_thread_id": first.id, "kind": "started"},
		},
		codexCall{
			name: "spawn_agent", args: record{"agent_type": "explorer", "message": "Read table.go."}, took: 50 * time.Millisecond,
			output: fmt.Sprintf(`{"agent_id":%q,"nickname":"Harbor"}`, second.id),
		})
	calls := t.run.Steps[len(t.run.Steps)-2:]
	t.answer("Nothing is dead.", tokens(400, 0, 12_000, 20))

	one := &Subagent{ID: first.id, File: first.file, Task: "look around", StartedBy: calls[0].SourceID}
	two := &Subagent{ID: second.id, File: second.file, Name: "explorer", Task: "Read table.go.", StartedBy: calls[1].SourceID}
	s.Subagents = []*Subagent{one, two}
	first.run, second.run = &one.Run, &two.Run
	// The file starts with what the parent had so far.
	for _, line := range t.lines[:copies] {
		var r record
		if err := json.Unmarshal(line, &r); err != nil {
			panic(fmt.Sprintf("samplekit: copy a record: %v", err))
		}
		first.line(r["type"].(string), r["payload"].(record))
	}
	first.begin()
	id := first.nextID("amsg_")
	first.response("agent_message", record{"id": id, "author": "/root", "recipient": "/root/look_around", "content": []any{
		record{"type": "input_text", "text": "Message Type: NEW_TASK\nTask name: /root/look_around\nSender: /root\nPayload:\n"},
		record{"type": "encrypted_content", "encrypted_content": codexSealed},
	}})
	one.Run.Requests = []Request{{RecordID: id, Prompt: "look around", At: first.clock}}
	first.answer("", tokens(700, 0, 2_000, 400), programCall("grep -rn unused .", "table.go:3: unused\n", 0, nil))
	first.answer("One function is unused.", tokens(100, 0, 2_500, 300))
	second.prompt("Read table.go.")
	second.answer("It is all in use.", tokens(800, 0, 0, 200))
	b.addThread(t)
	b.addThread(first)
	b.addThread(second)
}

func (b *builder) codexMarks() {
	s, t := b.codexSession("Codex: calls that did not run", shopFolder, newCodex, directModel, 70*time.Hour, nil)
	s.Title, s.Facts = "Clean up the build.", []string{"blocked_calls"}
	refused := `exec_command failed: CreateProcess { message: "Rejected(\"rejected by user\")" }`
	t.prompt(s.Title)
	call := func(command, mark string, output any, took time.Duration) codexCall {
		return codexCall{name: "exec_command", args: record{"cmd": command}, mark: mark, output: output, took: took}
	}
	t.answer("", tokens(500, 0, 2_000, 30), call("rm -rf build", "denied", refused, 2*time.Second))
	program := call("rm -rf dist", "denied", scriptOutput("failed", "Script error:\n"+refused), time.Second)
	program.program, program.tool = `const r = await tools.exec_command({cmd:"rm -rf dist"}); text(r.output)`, "exec_command"
	t.answer("", tokens(500, 0, 2_000, 30), program)
	t.answer("", tokens(500, 0, 2_000, 30), call("git push", "hook_blocked", "Command blocked by PreToolUse hook: not from here", time.Second))
	t.answer("", tokens(500, 0, 2_000, 30), codexCall{
		name: "remove", namespace: "mcp__files", tool: "mcp__files__remove", args: record{"path": "build"}, mark: "denied", took: time.Second,
		output: []any{record{"type": "input_text", "text": "Wall time: 1.0000 seconds\nOutput:"}, record{"type": "input_text", "text": "user rejected MCP tool call"}},
	})
	// A command prints the same words. That is its output, and nobody refused it.
	t.answer("", tokens(500, 0, 2_000, 30), shellCall("cat notes.txt", "Command blocked by PreToolUse hook: an example\n", 0, nil))
	t.answer("", tokens(500, 0, 2_000, 30), call("make clean", "interrupted", "aborted by user after 4.8s", 4800*time.Millisecond))
	t.event("turn_aborted", record{"turn_id": t.turn, "reason": "interrupted"})
	t.prompt("Go on.")
	t.answer("", tokens(500, 0, 2_000, 30), call("make clean", "no_result", nil, 0))
	b.addThread(t)
	b.answers.Extensions = append([]Extension{b.answers.Extensions[0], {Kind: "mcp_server", Name: "files", UsedSessions: 1, Uses: 1}}, b.answers.Extensions[1:]...)
}

// codexGrows ends in the middle of a record. Advance writes the rest, and a new turn.
func (b *builder) codexGrows() {
	s, t := b.codexSession("Codex: a file that grows", weatherFolder, newCodex, programModel, 10*time.Minute, nil)
	s.Title = "Show the wind."
	t.prompt(s.Title)
	call := programCall("npm test", "all good\n", 0, nil)
	t.answer("I run the tests.", tokens(600, 0, 1_000, 40), call)
	if !b.advanced {
		// The call has no result yet: its item is half written.
		item := t.lines[len(t.lines)-3]
		t.lines = append(t.lines[:len(t.lines)-3:len(t.lines)-3], item[:len(item)/2])
		step := &t.run.Steps[1]
		step.HasResult, step.Took, step.Mark = false, 0, "no_result"
		t.run.Requests[0].Length = step.At.Sub(t.run.Requests[0].At)
		b.addThread(t)
		return
	}
	t.answer("The wind shows.", tokens(100, 0, 1_500, 12))
	b.addThread(t)
}

// codexOther has what the reader does not know, and files that are no sessions.
func (b *builder) codexOther() {
	s, t := b.codexSession("Codex: records that no reader knows", "/home/dev/projects/sample-folder-harbor", newCodex, directModel, 40*time.Hour, nil)
	s.Title = "Say hello."
	t.prompt(s.Title)
	t.line("sample_future_record", record{"value": 1})
	t.event("sample_future_event", record{"value": 1})
	t.response("sample_future_part", record{"value": 1})
	t.item("SampleFutureItem", "item_1", t.clock, record{})
	t.answer("Hello.", tokens(300, 0, 0, 5))
	t.lines = append(t.lines, []byte("{\"timestamp\":\"2026\n"))
	b.answers.Skipped++
	b.addThread(t)
	b.answers.Unknown = append(b.answers.Unknown,
		Unknown{Level: "record_type", Name: "sample_future_record", Count: 1},
		Unknown{Level: "subtype", Name: "sample_future_event", Count: 1},
		Unknown{Level: "subtype", Name: "item_completed/SampleFutureItem", Count: 1},
		Unknown{Level: "block_type", Name: "sample_future_part", Count: 1},
	)
	// The first versions of Codex wrote other records. Their files are left out.
	b.files = append(b.files, file{
		path: "codex/sessions/2025/05/02/rollout-2025-05-02T10-00-00-" + uuidOf("a very old thread") + ".jsonl",
		data: encode(record{"id": uuidOf("a very old thread"), "timestamp": "2025-05-02T10:00:00.000Z", "instructions": nil}),
	})
}
