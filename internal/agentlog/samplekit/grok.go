package samplekit

import (
	"fmt"
	"net/url"
	"time"
)

// WriteGrok writes made-up sessions of Grok to dir, which it creates. The folder of the sessions is
// dir/grok/sessions, and the sign-in is beside it.
func WriteGrok(dir string, options Options) error {
	files := []file{{path: "grok/auth.json", data: []byte(`{"token":"` + NeverStored + `"}`)}}
	err := tell(options, nil, true, func(t *told) error {
		s := grokSession{told: t, files: &files, id: uuidOf("grok " + t.name)}
		s.tell("")
		return nil
	})
	if err != nil {
		return err
	}
	return writeFiles(dir, files)
}

// grokSession tells a tale as the updates of a session.
type grokSession struct {
	*told
	files *[]file
	id    string
	lines []record
	// prompt is the id of a turn, and began, stream are when it and its last answer began.
	prompt        string
	began, stream time.Time
	usage         grokUsage
}

// grokUsage is what a turn used, with what its subagents did.
type grokUsage struct {
	tokens       Tokens
	calls, turns int64
}

func (u *grokUsage) add(more *grokUsage) {
	u.tokens.Input += more.tokens.Input
	u.tokens.CacheRead += more.tokens.CacheRead
	u.tokens.Output += more.tokens.Output
	u.calls += more.calls
}

func (u *grokUsage) record() record {
	return record{
		"inputTokens": u.tokens.Input + u.tokens.CacheRead, "outputTokens": u.tokens.Output, "cachedReadTokens": u.tokens.CacheRead,
		"cacheCreationTokens": 0, "reasoningTokens": 5, "modelCalls": u.calls,
	}
}

func (s *grokSession) folderOf() string { return "grok/sessions/" + url.PathEscape(s.folder) + "/" + s.id + "/" }

// update adds a line. In the copy that a fork has, the envelope is new and the rest is not.
func (s *grokSession) update(kind string, fields record) {
	fields["sessionUpdate"] = kind
	written := s.clock
	if s.copies {
		written = s.forked
	}
	meta := record{"eventId": fmt.Sprintf("%s-%d", s.id, len(s.lines)), "agentTimestampMs": s.clock.UnixMilli()}
	if !s.stream.IsZero() {
		meta["promptId"], meta["streamStartMs"], meta["turnStartMs"] = s.prompt, s.stream.UnixMilli(), s.began.UnixMilli()
	}
	s.lines = append(s.lines, record{
		"timestamp": written.Unix(), "timestamp_us": written.UnixMicro(), "method": "session/update",
		"params": record{"sessionId": s.id, "update": fields, "_meta": meta},
	})
}

func grokText(text string) record { return record{"type": "text", "text": text} }

func (s *grokSession) tell(parent string) grokUsage {
	var all grokUsage
	for i, turn := range s.turns {
		s.turn(i)
		name := s.name
		if s.copies {
			name = s.goesOn
		}
		s.prompt, s.began, s.stream, s.usage = uuidOf(fmt.Sprintf("grok %s %d", name, i)), s.clock, time.Time{}, grokUsage{}
		s.update("user_message_chunk", record{"content": grokText(turn.prompt), "_meta": record{"modelId": taleModel, "promptIndex": i}})
		for j := range turn.answers {
			s.answer(&turn.answers[j])
		}
		s.stream = time.Time{}
		used := s.usage.record()
		used["modelUsage"], used["numTurns"] = record{taleModel: s.usage.record()}, s.usage.turns
		s.update("turn_completed", record{"prompt_id": s.prompt, "stop_reason": "end_turn", "usage": used})
		all.add(&s.usage)
	}
	summary := record{
		"info": record{"id": s.id, "cwd": s.folder}, "current_model_id": taleModel, "git_remotes": []string{}, "head_branch": "main",
		"session_summary": s.turns[0].prompt, "generated_title": s.title,
	}
	*s.files = append(*s.files,
		file{path: s.folderOf() + "updates.jsonl", data: jsonl(s.lines)},
		file{path: s.folderOf() + "summary.json", data: encode(summary)},
		file{path: s.folderOf() + "announcement_state.json", data: encode(record{"mcp_server_fingerprints": record{"tracker": record{"tool_count": 2}}})},
	)
	if parent != "" {
		*s.files = append(*s.files, file{path: parent + "subagents/" + s.id + "/meta.json", data: encode(record{
			"subagent_id": s.id, "child_session_id": s.id, "subagent_type": "general-purpose", "description": s.title, "status": "completed",
		})})
	}
	return all
}

func (s *grokSession) answer(a *taleAnswer) {
	s.stream = s.wait(time.Second)
	s.update("agent_thought_chunk", record{"content": grokText(NeverStored)})
	if a.text != "" {
		half := len(a.text) / 2
		s.update("agent_message_chunk", record{"content": grokText(a.text[:half])})
		s.wait(time.Second)
		s.update("agent_message_chunk", record{"content": grokText(a.text[half:])})
	}
	s.usage.add(&grokUsage{tokens: a.tokens, calls: 1})
	s.usage.turns++
	ids := make([]string, len(a.calls))
	for i := range a.calls {
		name, input := grokTool(&a.calls[i])
		ids[i] = "call_" + uuidOf(fmt.Sprintf("grok %s %d %d", a.text, i, s.stream.UnixMilli()))[:8]
		s.update("tool_call", record{"toolCallId": ids[i], "title": name, "rawInput": input, "_meta": record{"x.ai/tool": record{"name": name}}})
	}
	for i := range a.calls {
		if call := &a.calls[i]; !call.open {
			s.result(call, ids[i])
		}
	}
}

func (s *grokSession) result(call *taleCall, id string) {
	start := s.clock
	s.wait(call.took)
	status, text, raw := "completed", call.output, record{}
	switch {
	case call.refused:
		status, raw = "failed", nil
		text = "Tool `run_terminal_command` was not executed: Denied by permission policy: deny rule on bash matching \"git push*\""
	case call.do == runs:
		raw = record{"type": "Bash", "exit_code": call.exit, "truncated": false, "command": call.target}
	case call.do == asks:
		result := "OkayOutput"
		if call.failed {
			status, result = "failed", "Error"
		}
		raw = record{"type": "MCP", "server_name": call.server, "tool_name": call.target, "output": record{result: call.output}}
		text = ""
	case call.do == delegates:
		child := grokSession{told: &told{tale: call.to, clock: start}, files: s.files, id: uuidOf("grok " + call.to.name)}
		if s.goesOn == "" { // A fork has the call, and the session of the subagent stays with the first one.
			used := child.tell(s.folderOf())
			s.usage.add(&used)
		} else {
			var ignored []file
			child.files = &ignored
			used := child.tell("")
			s.usage.add(&used)
		}
		s.update("subagent_finished", record{"subagent_id": child.id, "child_session_id": child.id, "status": "completed"})
		raw = record{"type": "SubagentCompleted", "output": call.output, "subagent_id": child.id}
	default:
		raw = record{"type": "ReadFile"}
	}
	fields := record{"toolCallId": id, "status": status}
	if text != "" {
		fields["content"] = []record{{"type": "content", "content": grokText(text)}}
	}
	if raw != nil {
		fields["rawOutput"] = raw
	}
	s.update("tool_call_update", fields)
}

func grokTool(call *taleCall) (name string, input record) {
	switch call.do {
	case reads:
		return "read_file", record{"target_file": call.target}
	case learns:
		return "read_file", record{"target_file": skillFile(".grok")}
	case runs:
		return "run_terminal_command", record{"command": call.target, "description": "Run it"}
	case edits:
		return "search_replace", record{"file_path": call.target, "old_string": call.old, "new_string": call.changed}
	case asks:
		return "use_tool", record{"tool_name": call.server + "__" + call.target, "tool_input": call.arguments}
	default:
		return "spawn_subagent", record{"description": call.target, "prompt": call.to.turns[0].prompt, "subagent_type": "general-purpose"}
	}
}
