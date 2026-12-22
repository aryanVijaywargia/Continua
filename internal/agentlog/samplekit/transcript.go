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
	"strings"
	"time"
)

const (
	mainModel = "claude-opus-4-8"
	fastModel = "claude-haiku-4-5"

	oldVersion = "2.1.40"
	newVersion = "2.1.190"
)

type record = map[string]any

// transcript writes one history file and, at the same time, its part of the answer sheet.
type transcript struct {
	// sessionID is the id inside the records. The file's name can be another one.
	sessionID string
	agentID   string
	file      string
	folder    string
	branch    string
	version   string
	clock     time.Time

	lines  [][]byte
	run    *Run
	parent string
	ids    int
}

// newID returns the next id of the transcript in the shape of a UUID.
func (t *transcript) newID() string {
	t.ids++
	return uuidOf(fmt.Sprintf("%s#%d", t.file, t.ids))
}

func uuidOf(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	// The version and variant bits of a random UUID.
	sum[6] = sum[6]&0x0f | 0x40
	sum[8] = sum[8]&0x3f | 0x80
	h := hex.EncodeToString(sum[:16])
	return strings.Join([]string{h[:8], h[8:12], h[12:16], h[16:20], h[20:]}, "-")
}

// shortIDOf returns an id in the shape of a message, tool call or agent id.
func shortIDOf(prefix, seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return prefix + hex.EncodeToString(sum[:])[:20]
}

func (t *transcript) wait(d time.Duration) { t.clock = t.clock.Add(d) }

// line adds one record as it is.
func (t *transcript) line(r record) {
	t.lines = append(t.lines, encode(r))
}

// encode writes one line as JSON.stringify does, which leaves <, > and & as they are.
func encode(r record) []byte {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(r); err != nil {
		panic(fmt.Sprintf("samplekit: encode a record: %v", err))
	}
	return buf.Bytes()
}

// chained adds a record with the fields that every message has, and makes it the parent of
// the next one. It returns the uuid of the record.
func (t *transcript) chained(kind string, at time.Time, fields record) string {
	id := t.newID()
	r := record{
		"type":        kind,
		"uuid":        id,
		"parentUuid":  nil,
		"sessionId":   t.sessionID,
		"timestamp":   stamp(at),
		"cwd":         t.folder,
		"version":     t.version,
		"gitBranch":   t.branch,
		"isSidechain": t.agentID != "",
		"userType":    "external",
		"entrypoint":  "cli",
	}
	if t.parent != "" {
		r["parentUuid"] = t.parent
	}
	if t.agentID != "" {
		r["agentId"] = t.agentID
	}
	for key, value := range fields {
		r[key] = value
	}
	t.line(r)
	t.parent = id
	return id
}

func stamp(at time.Time) string { return at.UTC().Format("2006-01-02T15:04:05.000Z") }

// prompt adds a prompt that a person typed and starts a request.
func (t *transcript) prompt(text string) {
	t.promptWithID(text, uuidOf(fmt.Sprintf("%s prompt %d", t.file, len(t.run.Requests))))
}

func (t *transcript) promptWithID(text, promptID string) {
	if len(t.run.Requests) > 0 {
		t.wait(time.Minute) // the person reads the last answer
	}
	fields := record{
		"promptId": promptID,
		"message":  record{"role": "user", "content": text},
	}
	if t.agentID == "" {
		fields["permissionMode"] = "default"
		fields["origin"] = record{"kind": "human"}
	}
	id := t.chained("user", t.clock, fields)
	t.run.Requests = append(t.run.Requests, Request{RecordID: id, PromptID: promptID, Prompt: text, At: t.clock})
}

// note adds a user record that no person typed. It starts no request.
func (t *transcript) note(text string, fields record) {
	all := record{"message": record{"role": "user", "content": text}}
	for key, value := range fields {
		all[key] = value
	}
	t.chained("user", t.clock, all)
}

// call is one tool call of an answer.
type call struct {
	name  string
	input record
	// result is the text that the model got back.
	result string
	took   time.Duration
	// mark is the expected mark; "" is "ok".
	mark  string
	check *Check
	// details goes into toolUseResult. Without it, a failed call has its text there, and
	// another call has none.
	details any
	// hook is the name of the hook that stopped the call.
	hook string
	id   string
}

// answer is one answer of the model.
type answer struct {
	model    string
	text     string
	thinking string
	tokens   Tokens
	calls    []call
	// oneRecord puts all blocks into one record, as old versions did.
	oneRecord bool
	// extra has blocks that the kit adds after the text as they are.
	extra []any
}

// answer adds the records of one answer and the results of its calls. It moves the clock
// past the last result.
func (t *transcript) answer(a *answer) {
	t.wait(4 * time.Second)
	model := cmp.Or(a.model, mainModel)
	messageID := shortIDOf("msg_01", fmt.Sprintf("%s answer %d", t.file, len(t.run.Steps)))
	t.run.Steps = append(t.run.Steps, Step{
		SourceID: messageID, Kind: KindAnswer, Name: model, At: t.clock, Tokens: a.tokens,
	})

	var blocks []any
	if a.thinking != "" {
		blocks = append(blocks, record{"type": "thinking", "thinking": a.thinking, "signature": signatureOf(a.thinking)})
	}
	if a.text != "" {
		blocks = append(blocks, record{"type": "text", "text": a.text})
	}
	blocks = append(blocks, a.extra...)
	for i := range a.calls {
		a.calls[i].id = shortIDOf("toolu_01", fmt.Sprintf("%s call %d", messageID, i))
		blocks = append(blocks, record{
			"type": "tool_use", "id": a.calls[i].id, "name": a.calls[i].name, "input": a.calls[i].input,
		})
	}

	groups := [][]any{blocks}
	if !a.oneRecord {
		groups = groups[:0]
		for _, block := range blocks {
			groups = append(groups, []any{block})
		}
	}
	stop := "end_turn"
	if len(a.calls) > 0 {
		stop = "tool_use"
	}
	called := make([]callRecord, 0, len(a.calls))
	for i, group := range groups {
		if i > 0 {
			t.wait(20 * time.Millisecond)
		}
		id := t.chained("assistant", t.clock, record{
			"requestId": shortIDOf("req_01", messageID),
			"message": record{
				"id": messageID, "type": "message", "role": "assistant", "model": model,
				"content": group, "stop_reason": stop, "stop_sequence": nil, "usage": usage(a.tokens),
			},
		})
		for _, block := range group {
			if block.(record)["type"] == "tool_use" {
				called = append(called, callRecord{id: id, at: t.clock})
			}
		}
	}
	t.results(a.calls, called)
	t.endRequest()
}

// signatureOf stands for the encrypted text that comes with the model's thinking.
func signatureOf(thinking string) string { return shortIDOf("sig_", thinking) }

func usage(tokens Tokens) record {
	return record{
		"input_tokens":                tokens.Input,
		"cache_creation_input_tokens": tokens.CacheWrite,
		"cache_read_input_tokens":     tokens.CacheRead,
		"output_tokens":               tokens.Output,
		"service_tier":                "standard",
	}
}

// callRecord is the record that has a tool call.
type callRecord struct {
	id string
	at time.Time
}

// results adds the result of each call when the call is over, so two calls of one answer
// can end in the other order.
func (t *transcript) results(calls []call, called []callRecord) {
	order := make([]int, len(calls))
	for i := range calls {
		order[i] = i
		t.run.Steps = append(t.run.Steps, calls[i].step(called[i].at))
	}
	end := func(i int) time.Time { return called[i].at.Add(calls[i].took) }
	slices.SortStableFunc(order, func(a, b int) int { return end(a).Compare(end(b)) })
	for _, i := range order {
		c := &calls[i]
		if c.mark == "no_result" {
			continue
		}
		at := end(i)
		if c.hook != "" {
			t.chained("attachment", at, record{"attachment": record{
				"type": "hook_blocking_error", "hookName": c.hook, "hookEvent": "PreToolUse", "toolUseID": c.id,
				"blockingError": record{"blockingError": c.result, "command": "./hooks/guard.sh"},
			}})
		}
		block := record{"type": "tool_result", "tool_use_id": c.id, "content": c.result}
		details := c.details
		if c.failed() {
			block["is_error"] = true
			if details == nil {
				details = "Error: " + c.result
			}
		}
		fields := record{
			"message":                 record{"role": "user", "content": []any{block}},
			"sourceToolAssistantUUID": called[i].id,
		}
		if details != nil {
			fields["toolUseResult"] = details
		}
		t.chained("user", at, fields)
		if at.After(t.clock) {
			t.clock = at
		}
	}
}

func (c *call) failed() bool {
	return c.mark == "error" || c.mark == "denied" || c.mark == "hook_blocked"
}

func (c *call) step(at time.Time) Step {
	mark := c.mark
	if mark == "" {
		mark = "ok"
	}
	step := Step{SourceID: c.id, Kind: KindTool, Name: c.name, At: at, Mark: mark, Check: c.check}
	if mark != "no_result" {
		step.HasResult, step.Took = true, c.took
	}
	return step
}

func (t *transcript) endRequest() {
	if n := len(t.run.Requests); n > 0 {
		request := &t.run.Requests[n-1]
		request.Length = t.clock.Sub(request.At)
	}
}

// compact adds the marker and the summary that an agent writes when it shortens its context.
func (t *transcript) compact(tokensBefore int) {
	t.wait(30 * time.Second)
	last := t.parent
	t.parent = ""
	id := t.chained("system", t.clock, record{
		"subtype":           "compact_boundary",
		"content":           "Conversation compacted",
		"level":             "info",
		"isMeta":            false,
		"logicalParentUuid": last,
		"compactMetadata":   record{"trigger": "auto", "preTokens": tokensBefore},
	})
	t.run.Steps = append(t.run.Steps, Step{SourceID: id, Kind: KindCompaction, Name: "auto", At: t.clock})
	t.note("This session is being continued from a previous conversation that ran out of context. "+
		"Summary: the parser works and two tests are left.",
		record{"isCompactSummary": true, "isVisibleInTranscriptOnly": true})
	t.endRequest()
}

// copyFrom starts the transcript with the first n lines of other, as a continued session
// does. The copies keep their uuids and message ids, and count in owner unless they were
// copies in other already. change edits each copied record.
func (t *transcript) copyFrom(other *transcript, n int, owner string, change func(record)) {
	seen := map[string]bool{}
	for _, raw := range other.lines[:n] {
		var r record
		if err := json.Unmarshal(raw, &r); err != nil {
			panic(fmt.Sprintf("samplekit: copy a record: %v", err))
		}
		for _, id := range sourceIDs(r) {
			seen[id] = true
		}
		if id, ok := r["uuid"].(string); ok {
			t.parent = id
		}
		if change != nil {
			change(r)
			raw = encode(r)
		}
		t.lines = append(t.lines, raw)
	}
	for _, request := range other.run.Requests {
		if seen[request.RecordID] {
			request.Inherited = true
			t.run.Requests = append(t.run.Requests, request)
		}
	}
	for i := range other.run.Steps {
		step := other.run.Steps[i]
		if seen[step.SourceID] {
			if !step.Inherited {
				step.Inherited, step.CountedIn = true, owner
			}
			t.run.Steps = append(t.run.Steps, step)
		}
	}
}

// sourceIDs returns the ids by which the answer sheet names what is in a record.
func sourceIDs(r record) []string {
	var ids []string
	if id, ok := r["uuid"].(string); ok {
		ids = append(ids, id)
	}
	message, ok := r["message"].(record)
	if !ok {
		return ids
	}
	if id, ok := message["id"].(string); ok {
		ids = append(ids, id)
	}
	blocks, _ := message["content"].([]any)
	for _, block := range blocks {
		if b, ok := block.(record); ok && b["type"] == "tool_use" {
			ids = append(ids, b["id"].(string))
		}
	}
	return ids
}

func (t *transcript) bytes() []byte { return bytes.Join(t.lines, nil) }

// folderName is how Claude Code names the history folder of a working folder.
func folderName(folder string) string {
	return strings.NewReplacer("/", "-", ".", "-").Replace(folder)
}

func mainFile(folder, id string) string {
	return path.Join("claude/projects", folderName(folder), id+".jsonl")
}

func subagentFile(folder, sessionID, agentID string) string {
	return path.Join("claude/projects", folderName(folder), sessionID, "subagents", "agent-"+agentID+".jsonl")
}
