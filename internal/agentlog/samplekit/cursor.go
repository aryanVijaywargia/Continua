package samplekit

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// WriteCursor writes made-up sessions of Cursor to dir, which it creates. The folder of the projects is
// dir/cursor/projects. The last one is as an older version wrote it: without marks and times in the prompts.
func WriteCursor(dir string, options Options) error {
	var files []file
	written := map[string]time.Time{}
	err := tell(options, nil, true, func(t *told) error {
		s := cursorSession{told: t, id: uuidOf("cursor " + t.name), old: t.name == "flag", files: &files, written: written}
		s.tell("")
		return nil
	})
	if err != nil {
		return err
	}
	if err := writeFiles(dir, files); err != nil {
		return err
	}
	for name, at := range written {
		if err := os.Chtimes(filepath.Join(dir, filepath.FromSlash(name)), at, at); err != nil {
			return fmt.Errorf("set the time of %s: %w", name, err)
		}
	}
	return makeDatabase(dir, "cursor/ai-tracking/ai-code-tracking.db", `
CREATE TABLE conversation_summaries (conversationId TEXT PRIMARY KEY, title TEXT, tldr TEXT, model TEXT, updatedAt INTEGER);
CREATE TABLE ai_code_hashes (hash TEXT PRIMARY KEY, fileName TEXT)`, func(run func(string, ...any)) error {
		run(`INSERT INTO conversation_summaries VALUES (?, 'Tide clock is late in winter', ?, ?, 0)`, uuidOf("cursor winter"), NeverStored, taleModel)
		run(`INSERT INTO ai_code_hashes VALUES (?, 'clock.go')`, NeverStored)
		return nil
	})
}

// cursorSession tells a tale as the lines of a transcript.
type cursorSession struct {
	*told
	id      string
	old     bool
	files   *[]file
	written map[string]time.Time
	lines   []record
}

func (s *cursorSession) message(role string, content ...record) {
	s.lines = append(s.lines, record{"role": role, "message": record{"content": content}})
}

// tell writes the session, or a subagent of the parent.
func (s *cursorSession) tell(parent string) {
	for i, turn := range s.turns {
		s.turn(i)
		prompt := turn.prompt
		if parent == "" && !s.old {
			prompt = "<timestamp>" + s.clock.In(time.FixedZone("", 3600)).Format("Monday, Jan 2, 2006, 3:04 PM") + " (UTC+1)</timestamp>\n" +
				"<attached_files>" + NeverStored + "</attached_files>\n<user_query>\n" + prompt + "\n</user_query>"
		}
		s.message("user", grokText(prompt))
		for j := range turn.answers {
			s.answer(&turn.answers[j])
		}
	}
	if !s.old {
		s.lines = append(s.lines, record{"type": "turn_ended", "status": "success"})
	}
	name := "cursor/projects/" + strings.ReplaceAll(strings.Trim(s.folder, "/"), "/", "-") + "/agent-transcripts/"
	switch {
	case parent != "":
		name += parent + "/subagents/" + s.id
	case s.old:
		name += s.id
	default:
		name += s.id + "/" + s.id
	}
	name += ".jsonl"
	*s.files = append(*s.files, file{path: name, data: jsonl(s.lines)})
	s.written[name] = s.clock
}

func (s *cursorSession) answer(a *taleAnswer) {
	s.wait(2 * time.Second)
	content := make([]record, 0, 1+len(a.calls))
	content = append(content, grokText(strings.TrimSpace(a.text+"\n\n[REDACTED]")))
	for i := range a.calls {
		name, input := cursorTool(&a.calls[i])
		content = append(content, record{"type": "tool_use", "name": name, "input": input})
	}
	s.message("assistant", content...)
	for i := range a.calls {
		call := &a.calls[i]
		if call.do == delegates && s.goesOn == "" { // The subagent stays with the first session.
			child := cursorSession{told: &told{tale: call.to, clock: s.clock}, id: uuidOf("cursor " + call.to.name), files: s.files, written: s.written}
			child.tell(s.id)
		}
		s.wait(call.took)
	}
}

func cursorTool(call *taleCall) (name string, input any) {
	switch call.do {
	case reads:
		return "Read", record{"path": call.target}
	case learns:
		return "Read", record{"path": skillFile(".cursor")}
	case runs:
		return "Shell", record{"command": call.target, "description": "Run it"}
	case edits:
		if strings.HasSuffix(call.target, ".ts") {
			return "ApplyPatch", "*** Begin Patch\n*** Update File: " + call.target + "\n@@\n-" + call.old + "\n+" + call.changed + "\n*** End Patch"
		}
		return "StrReplace", record{"path": call.target, "old_string": call.old, "new_string": call.changed}
	case asks:
		return "CallMcpTool", record{"server": call.server, "toolName": call.target, "arguments": call.arguments}
	default:
		return "Task", record{"description": call.target, "prompt": call.to.turns[0].prompt, "subagent_type": "generalPurpose"}
	}
}
