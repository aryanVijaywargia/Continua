package samplekit

import (
	"encoding/binary"
	"fmt"
	"strings"
	"time"
)

// WriteAntigravity writes made-up conversations of Antigravity to dir, which it creates. The folder of
// Gemini is dir/gemini.
//
// One of them is of the app and has a copy in the folder of the IDE, and one is of the command.
func WriteAntigravity(dir string, options Options) error {
	var files []file
	apps := map[string]string{"winter": "antigravity", "flag": "antigravity-cli"}
	type listed struct{ id, title, uris string }
	lists := map[string][]listed{}
	err := tell(options, []action{delegates}, false, func(t *told) error {
		c := antigravity{told: t}
		c.tell()
		app := apps[t.name]
		id := uuidOf("antigravity " + t.name)
		const logs = "/.system_generated/logs/"
		files = append(files,
			file{path: "gemini/" + app + "/brain/" + id + logs + "transcript_full.jsonl", data: jsonl(c.steps)},
			file{path: "gemini/" + app + "/brain/" + id + logs + "transcript.jsonl", data: jsonl(c.steps[:len(c.steps)-1])},
			file{path: "gemini/" + app + "/brain/" + id + "/.system_generated/terminals/" + id + ".env", data: []byte("TOKEN=" + NeverStored + "\n")},
		)
		folders := []string{app}
		if t.name == "winter" {
			folders = append(folders, "antigravity-ide")
			files = append(files, file{path: "gemini/antigravity-ide/brain/" + id + logs + "transcript.jsonl", data: jsonl(c.steps[:3])})
		}
		for _, folder := range folders {
			if err := makeDatabase(dir, "gemini/"+folder+"/conversations/"+id+".db", antigravitySchema, c.fill); err != nil {
				return err
			}
		}
		lists[app] = append(lists[app], listed{id: id, title: t.title, uris: `["file://` + t.folder + `"]`})
		return nil
	})
	if err != nil {
		return err
	}
	for app, rows := range lists {
		err := makeDatabase(dir, "gemini/"+app+"/conversation_summaries.db", antigravityList, func(run func(string, ...any)) error {
			for _, row := range rows {
				run(`INSERT INTO conversation_summaries (conversation_id, title, preview, workspace_uris) VALUES (?, ?, ?, ?)`, row.id, row.title, NeverStored, row.uris)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return writeFiles(dir, files)
}

const (
	antigravitySchema = `
CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER, step_payload BLOB);
CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB, size INTEGER)`
	antigravityList = `CREATE TABLE conversation_summaries (conversation_id TEXT PRIMARY KEY, title TEXT, preview TEXT, step_count INTEGER, workspace_uris TEXT)`
)

// antigravity tells a tale as the steps of a conversation.
type antigravity struct {
	*told
	steps []record
	usage []Tokens
}

func (c *antigravity) step(source, kind, status string, fields record) {
	r := record{"step_index": len(c.steps), "source": source, "type": kind, "status": status, "created_at": c.clock.UTC().Format(time.RFC3339)}
	for key, value := range fields {
		r[key] = value
	}
	c.steps = append(c.steps, r)
}

func (c *antigravity) tell() {
	for _, turn := range c.turns {
		c.wait(20 * time.Second)
		c.step("USER_EXPLICIT", "USER_INPUT", "DONE", record{
			"content": "<USER_REQUEST>\n" + turn.prompt + "\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: noon.\n</ADDITIONAL_METADATA>",
		})
		c.step("SYSTEM", "CONVERSATION_HISTORY", "DONE", record{})
		for i := range turn.answers {
			a := &turn.answers[i]
			c.wait(5 * time.Second)
			calls := make([]record, len(a.calls))
			for j := range a.calls {
				calls[j] = antigravityCall(&a.calls[j], c.folder)
			}
			fields := record{"content": a.text, "thinking": NeverStored}
			if len(calls) > 0 {
				fields["tool_calls"] = calls
			}
			c.step("MODEL", "PLANNER_RESPONSE", "DONE", fields)
			c.usage = append(c.usage, a.tokens)
			for j := range a.calls {
				c.result(&a.calls[j])
			}
		}
	}
}

func antigravityCall(call *taleCall, folder string) record {
	var name string
	var args record
	switch call.do {
	case reads:
		name, args = "view_file", record{"AbsolutePath": call.target}
	case learns:
		name, args = "view_file", record{"AbsolutePath": skillFile(".agents"), "IsSkillFile": true}
	case runs:
		name, args = "run_command", record{"CommandLine": call.target, "Cwd": folder, "WaitMsBeforeAsync": 5000}
	case edits:
		name, args = "replace_file_content", record{"TargetFile": call.target, "TargetContent": call.old, "ReplacementContent": call.changed}
	case asks:
		name, args = "call_mcp_tool", record{"ServerName": call.server, "ToolName": call.target, "Arguments": call.arguments}
	case delegates: // The files of a subagent are not known.
	}
	args["toolAction"], args["toolSummary"] = "Working", "A step"
	return record{"name": name, "args": args}
}

func (c *antigravity) result(call *taleCall) {
	from := c.clock
	c.wait(call.took)
	text := "Created At: " + from.UTC().Format(time.RFC3339) + "\n"
	status, fields := "DONE", record{}
	switch {
	case call.open:
		c.step("MODEL", "RUN_COMMAND", "RUNNING", record{"content": text})
		return
	case call.refused:
		status, fields["error"] = "ERROR", "user denied permission to run the command"
	case call.failed:
		status, fields["error"] = "ERROR", call.output
	}
	text += "Completed At: " + c.clock.UTC().Format(time.RFC3339) + "\n"
	kind := "GENERIC"
	if call.do == runs && !call.refused {
		kind = "RUN_COMMAND"
		text += fmt.Sprintf("\n\t\t\t\tThe command exited with code %d.\n\t\t\t\tOutput:\n%s", call.exit, call.output)
		text = strings.Replace(text, "with code 0.", "with code 0", 1)
	} else if status == "DONE" {
		text += call.output
	}
	fields["content"] = text
	c.step("MODEL", kind, status, fields)
}

// fill writes the database of the conversation: an answer has one row in gen_metadata.
func (c *antigravity) fill(run func(string, ...any)) error {
	for i, step := range c.steps {
		kind := 21
		if step["type"] == "PLANNER_RESPONSE" {
			kind = 15
		}
		run(`INSERT INTO steps (idx, step_type, status) VALUES (?, ?, 3)`, i, kind)
	}
	for i, used := range c.usage {
		counts := protoNumber(protoNumber(nil, 2, used.Input), 3, used.Output)
		if used.CacheRead > 0 { // A count of 0 is not there.
			counts = protoNumber(counts, 5, used.CacheRead)
		}
		about := protoText(protoText(nil, 4, counts), 19, []byte(taleModel))
		data := protoText(nil, 1, about)
		run(`INSERT INTO gen_metadata (idx, data, size) VALUES (?, ?, ?)`, i, data, len(data))
	}
	return nil
}

func protoNumber(message []byte, field uint64, value int64) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(message, field<<3), uint64(value)) //nolint:gosec // No count is negative.
}

func protoText(message []byte, field uint64, text []byte) []byte {
	message = binary.AppendUvarint(binary.AppendUvarint(message, field<<3|2), uint64(len(text)))
	return append(message, text...)
}
