package samplekit

import (
	"strings"
	"time"
)

// WriteOpenCode writes made-up sessions of OpenCode to dir, which it creates. Its data folder is
// dir/opencode, and its settings, with an MCP server, are in dir/opencode-config.
//
// The database is one that OpenCode 2.x took over from 1.x: a session of the old version is still in the
// old tables only.
func WriteOpenCode(dir string, options Options) error {
	err := makeDatabase(dir, "opencode/opencode.db", openCodeSchema, func(run func(string, ...any)) error {
		run(`INSERT INTO credential (id, value) VALUES ('provider', ?)`, NeverStored)
		run(`INSERT INTO instruction_blob (hash, value) VALUES ('skills', ?)`,
			"["+string(encode(record{"id": taleSkill, "name": taleSkill, "description": "Write the release notes."}))+"]")
		return tell(options, nil, true, func(t *told) error {
			s := openCode{told: t, run: run, id: openCodeID("ses", t.name), old: t.name == "flag"}
			s.tell("")
			return nil
		})
	})
	if err != nil {
		return err
	}
	return writeFiles(dir, []file{
		{path: "opencode/auth.json", data: []byte(`{"provider":"` + NeverStored + `"}`)},
		{path: "opencode-config/opencode.json", data: []byte(`{"mcp":{"tracker":{"type":"local","command":["tracker"],"environment":{"TOKEN":"` + NeverStored + `"}}}}`)},
	})
}

const openCodeSchema = `
CREATE TABLE credential (id text PRIMARY KEY, value text);
CREATE TABLE session (id text PRIMARY KEY, project_id text, parent_id text, directory text NOT NULL, title text NOT NULL,
	version text NOT NULL, agent text, time_created integer NOT NULL, time_updated integer NOT NULL);
CREATE TABLE message (id text PRIMARY KEY, session_id text NOT NULL, time_created integer NOT NULL, time_updated integer NOT NULL, data text NOT NULL);
CREATE TABLE part (id text PRIMARY KEY, message_id text NOT NULL, session_id text NOT NULL, time_created integer NOT NULL,
	time_updated integer NOT NULL, data text NOT NULL);
CREATE TABLE session_v2 (id text PRIMARY KEY, project_id text, parent_id text, fork_session_id text, directory text NOT NULL, title text,
	version text NOT NULL, agent text, time_created integer NOT NULL, time_updated integer NOT NULL);
CREATE TABLE session_message (id text PRIMARY KEY, session_id text NOT NULL, type text NOT NULL, seq integer NOT NULL,
	time_created integer NOT NULL, time_updated integer NOT NULL, data text NOT NULL);
CREATE TABLE session_part (message_id text NOT NULL, session_id text NOT NULL, ordinal integer NOT NULL, type text NOT NULL, call_id text,
	time_created integer NOT NULL, time_updated integer NOT NULL, data text NOT NULL, PRIMARY KEY (message_id, ordinal));
CREATE TABLE instruction_state (session_id text PRIMARY KEY, current_values text NOT NULL);
CREATE TABLE instruction_blob (hash text PRIMARY KEY, value text)`

func openCodeID(kind, seed string) string {
	return kind + "_" + strings.ReplaceAll(uuidOf("opencode "+kind+" "+seed), "-", "")[:26]
}

// openCode tells a tale as the rows of a session.
type openCode struct {
	*told
	run func(string, ...any)
	id  string
	// old is true for the tables of OpenCode 1.x.
	old  bool
	rows int
}

func (s *openCode) tell(parent string) {
	first := s.clock
	if s.goesOn != "" {
		first = s.forked
	}
	for i, turn := range s.turns {
		s.turn(i)
		at := s.clock
		times := record{"time": record{"created": at.UnixMilli()}}
		if s.goesOn != "" && !s.copies {
			s.message("synthetic", at, times, "<fork-notice>\nThis conversation is a fork of another conversation.\n</fork-notice>")
		}
		kind := "user"
		if !s.old && i == 1 && s.goesOn == "" {
			kind = "synthetic" // A plugin asks for the second turn.
		}
		asked := s.message(kind, at, times, turn.prompt)
		if s.old {
			s.part(asked, 0, record{"type": "text", "text": turn.prompt}, at)
		}
		for j := range turn.answers {
			s.answer(asked, &turn.answers[j])
		}
		if !s.old {
			s.message("idle", s.clock, record{"time": record{"created": s.clock.UnixMilli()}, "outcome": "succeeded"}, "")
		}
	}
	table, version, agent := "session_v2", "2.6.7", any(nil)
	if s.old {
		table, version = "session", "1.19.6"
	}
	if parent != "" {
		agent = "general"
	}
	s.run(`INSERT INTO `+table+` (id, project_id, parent_id, directory, title, version, agent, time_created, time_updated) VALUES (?, 'tides', nullif(?, ''), ?, ?, ?, ?, ?, ?)`,
		s.id, parent, s.folder, s.title, version, agent, first.UnixMilli(), s.clock.UnixMilli())
	if !s.old {
		s.run(`INSERT INTO instruction_state (session_id, current_values) VALUES (?, '{"core/skill-guidance":"skills"}')`, s.id)
	}
}

// message adds a row for a message and returns its id.
func (s *openCode) message(kind string, at time.Time, data record, text string) string {
	s.rows++
	id := openCodeID("msg", s.id+string(rune('a'+s.rows)))
	ms := at.UnixMilli()
	if s.old {
		data["role"] = kind
		s.run(`INSERT INTO message (id, session_id, time_created, time_updated, data) VALUES (?, ?, ?, ?, ?)`, id, s.id, ms, ms, string(encode(data)))
		return id
	}
	switch kind {
	case "user":
		data["text"], data["files"] = text, []string{}
	case "synthetic":
		data["text"] = text
	}
	s.run(`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, s.id, kind, s.rows*3, ms, ms, string(encode(data)))
	return id
}

func (s *openCode) part(message string, n int, data record, at time.Time) {
	ms := at.UnixMilli()
	if s.old {
		s.run(`INSERT INTO part (id, message_id, session_id, time_created, time_updated, data) VALUES (?, ?, ?, ?, ?, ?)`,
			message+string(rune('a'+n)), message, s.id, ms, ms, string(encode(data)))
		return
	}
	s.run(`INSERT INTO session_part (message_id, session_id, ordinal, type, time_created, time_updated, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		message, s.id, n, data["type"], ms, ms, string(encode(data)))
}

func (s *openCode) answer(asked string, a *taleAnswer) {
	from := s.clock
	streamed := s.wait(2 * time.Second)
	parts := append(make([]record, 0, 2+len(a.calls)), record{"type": "reasoning", "text": NeverStored}, record{"type": "text", "text": a.text})
	for i := range a.calls {
		parts = append(parts, s.call(&a.calls[i], openCodeID("call", a.text+string(rune('a'+i)))))
	}
	times := record{"created": from.UnixMilli(), "completed": s.clock.UnixMilli()}
	if s.copies { // OpenCode writes when it made the copy.
		times["completed"] = s.forked.UnixMilli()
	}
	data := record{"time": times, "tokens": record{
		"input": a.tokens.Input, "output": a.tokens.Output - 5, "reasoning": 5, "cache": record{"read": a.tokens.CacheRead, "write": a.tokens.CacheWrite},
	}}
	if s.old {
		data["parentID"], data["modelID"], data["providerID"] = asked, taleModel, "fake"
	} else {
		times["streamed"], data["model"] = streamed.UnixMilli(), record{"id": taleModel, "providerID": "fake"}
	}
	id := s.message("assistant", from, data, "")
	for i, part := range parts {
		s.part(id, i, part, from)
	}
}

func (s *openCode) call(call *taleCall, id string) record {
	name, input := s.tool(call)
	start := s.clock
	s.wait(call.took)
	about := record{"truncated": false}
	state := record{"status": "completed", "input": input, "metadata": about}
	failure, problem := "", "tool.execution"
	switch {
	case call.open:
		state["status"] = "running"
	case call.refused:
		failure, problem = "Permission denied: shell", "permission.rejected"
		if s.old {
			failure = "The user rejected permission to use this specific tool call."
		}
	case call.failed:
		failure = call.output
	case call.do == runs:
		about["exit"] = call.exit
	case call.do == delegates:
		child := openCode{told: &told{tale: call.to, clock: start}, run: s.run, id: openCodeID("ses", call.to.name), old: s.old}
		if s.goesOn == "" { // A fork has the call, and the session of the subagent stays with the first one.
			child.tell(s.id)
		}
		about[map[bool]string{true: "sessionId", false: "sessionID"}[s.old]] = child.id
	}
	times := record{"start": start.UnixMilli()}
	if !call.open {
		times["end"] = s.clock.UnixMilli()
	}
	if s.old {
		if state["output"] = call.output; failure != "" {
			state["status"], state["error"] = "error", failure
		}
		state["time"] = times
		return record{"type": "tool", "tool": name, "callID": id, "state": state}
	}
	state["content"] = []record{{"type": "text", "text": call.output}}
	if call.do == runs && call.exit != 0 {
		state["content"] = []record{{"type": "text", "text": call.output}, {"type": "text", "text": "Exit code: 1"}}
	}
	if failure != "" {
		state["status"], state["error"] = "error", record{"type": problem, "message": failure}
	}
	return record{"type": "tool", "id": id, "name": name, "state": state, "time": record{
		"created": start.UnixMilli(), "ran": start.UnixMilli(), "completed": times["end"],
	}}
}

// tool returns what a version of OpenCode calls a tool, and its arguments.
func (s *openCode) tool(call *taleCall) (name string, input record) {
	file, shell, helper := "path", "shell", "subagent"
	if s.old {
		file, shell, helper = "filePath", "bash", "task"
	}
	switch call.do {
	case reads:
		return "read", record{file: call.target}
	case runs:
		return shell, record{"command": call.target, "description": "Run it"}
	case edits:
		return "edit", record{file: call.target, "oldString": call.old, "newString": call.changed}
	case asks:
		return call.server + "_" + call.target, call.arguments
	case learns:
		return "skill", record{"name": call.target, "id": call.target}
	default:
		return helper, record{"description": call.target, "prompt": call.to.turns[0].prompt, "agent": "general"}
	}
}
