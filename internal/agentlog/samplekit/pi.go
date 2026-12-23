package samplekit

import (
	"fmt"
	"strings"
	"time"
)

// WritePi writes made-up sessions of Pi to dir, which it creates. The folder of the sessions is dir/pi.
func WritePi(dir string, options Options) error {
	var files []file
	names := map[string]string{}
	err := tell(options, []action{delegates}, true, func(t *told) error {
		s := piSession{told: t}
		s.tell()
		names[t.name] = "pi/--" + strings.ReplaceAll(strings.Trim(t.folder, "/"), "/", "-") + "--/" +
			strings.NewReplacer(":", "-", ".", "-").Replace(isoTime(s.first)) + "_" + uuidOf("pi "+t.name) + ".jsonl"
		start := record{"type": "session", "version": 3, "id": uuidOf("pi " + t.name), "timestamp": isoTime(s.first), "cwd": t.folder}
		if t.goesOn != "" {
			start["parentSession"] = "/home/dev/.pi/agent/sessions/" + strings.TrimPrefix(names[t.goesOn], "pi/")
		}
		files = append(files, file{path: names[t.name], data: jsonl(append([]record{start}, s.entries...))})
		return nil
	})
	if err != nil {
		return err
	}
	return writeFiles(dir, files)
}

func isoTime(at time.Time) string { return at.UTC().Format("2006-01-02T15:04:05.000Z") }

// piSession tells a tale as the lines of a session.
type piSession struct {
	*told
	first   time.Time
	entries []record
	last    any
	// own is true after what a fork has from the session that it goes on from.
	own bool
}

// entry adds a line. A fork starts with the same ones as the session that it goes on from.
func (s *piSession) entry(kind string, fields record) {
	name := s.name
	if s.goesOn != "" && !s.own {
		name = s.goesOn
	}
	id := uuidOf(fmt.Sprintf("pi %s %d %s", name, len(s.entries), isoTime(s.clock)))[:8]
	fields["type"], fields["id"], fields["parentId"], fields["timestamp"] = kind, id, s.last, isoTime(s.clock)
	s.last = id
	s.entries = append(s.entries, fields)
}

func (s *piSession) message(role string, fields record) {
	fields["role"] = role
	s.entry("message", record{"message": fields})
}

func (s *piSession) tell() {
	s.first = s.clock
	s.entry("model_change", record{"provider": "fake", "modelId": taleModel})
	s.message("system", record{"content": "", "sections": record{
		"preamble": "You are a coding assistant.",
		"skills": "<skills>\n<available_skills>\n  <skill>\n    <name>" + taleSkill + "</name>\n    <description>Write the release notes.</description>\n    <location>" +
			skillFile(".agents") + "</location>\n  </skill>\n</available_skills>\n</skills>",
		"codemode": "<codemode>\nNamespaces of tools scripts can call:\n- mcp__tracker (2 tools)\n</codemode>",
	}})
	for _, turn := range s.turns {
		s.wait(20 * time.Second)
		s.message("user", record{"content": []record{{"type": "text", "text": turn.prompt}}, "timestamp": s.clock.UnixMilli()})
		for i := range turn.answers {
			s.answer(&turn.answers[i])
		}
		s.own = true
	}
	if s.name == "winter" {
		s.entry("session_info", record{"name": s.title})
	}
}

func (s *piSession) answer(a *taleAnswer) {
	start := s.clock
	s.wait(2 * time.Second)
	content := []record{{"type": "thinking", "thinking": NeverStored}, {"type": "text", "text": a.text}}
	ids := make([]string, len(a.calls))
	for i := range a.calls {
		name, arguments := piTool(&a.calls[i])
		ids[i] = "call_" + uuidOf(fmt.Sprintf("pi %s %d", a.text, i))[:8]
		content = append(content, record{"type": "toolCall", "id": ids[i], "name": name, "arguments": arguments})
	}
	s.message("assistant", record{
		"content": content, "provider": "fake", "model": taleModel, "stopReason": "stop", "timestamp": start.UnixMilli(), "durationMs": 2000,
		"usage": record{"input": a.tokens.Input, "output": a.tokens.Output, "cacheRead": a.tokens.CacheRead, "cacheWrite": a.tokens.CacheWrite, "reasoning": 5},
	})
	for i := range a.calls {
		if call := &a.calls[i]; !call.open {
			s.result(call, ids[i])
		}
	}
}

func (s *piSession) result(call *taleCall, id string) {
	s.wait(call.took)
	name, _ := piTool(call)
	text := call.output
	result := record{"toolCallId": id, "toolName": name, "timestamp": s.clock.UnixMilli(), "durationMs": call.took.Milliseconds()}
	switch {
	case call.refused:
		text = "Blocked by user"
	case call.exit != 0:
		text += fmt.Sprintf("\n\nCommand exited with code %d", call.exit)
	case call.do == asks:
		status := "ok"
		inner := record{"id": id + "/1", "name": "mcp__" + call.server + "__" + call.target, "arguments": call.arguments, "durationMs": call.took.Milliseconds()}
		if call.failed {
			status, inner["error"] = "error", call.output
		}
		inner["status"] = status
		result["nestedCalls"] = record{"calls": []record{inner}, "complete": true}
		text = "Script completed\nOutput:\n" + call.output
	}
	result["isError"] = call.refused || call.exit != 0
	result["content"] = []record{{"type": "text", "text": text}}
	s.message("toolResult", result)
}

func piTool(call *taleCall) (name string, arguments record) {
	switch call.do {
	case reads:
		return "read", record{"path": call.target}
	case learns:
		return "read", record{"path": skillFile(".agents")}
	case runs:
		return "bash", record{"command": call.target}
	case edits:
		return "edit", record{"path": call.target, "edits": []record{{"oldText": call.old, "newText": call.changed}}}
	default: // Pi calls the tools of an MCP server from a program.
		return "codemode", record{"code": "return await tools.mcp__" + call.server + "__" + call.target + "({ id: 41 })"}
	}
}
