package grok

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog/readtest"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/agentlog/whole"
)

func TestHistory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, samplekit.WriteGrok(dir, samplekit.Options{}))
	readtest.Same(t, "sample", NewHistory(filepath.Join(dir, "grok", "sessions")))
}

// writeSession writes the updates of a session in the folder of a project. Each has the fields of an update
// and, after a "|", those beside it. A second passes with each line.
func writeSession(t *testing.T, root, project, id string, start int64, updates ...string) {
	t.Helper()
	var lines strings.Builder
	for i, update := range updates {
		fields, meta, _ := strings.Cut(update, "|")
		if meta != "" {
			meta = "," + meta
		}
		fmt.Fprintf(&lines, `{"params":{"update":{"sessionUpdate":%s},"_meta":{"agentTimestampMs":%d%s}}}`+"\n", fields, start+int64(i)*1000, meta)
	}
	dir := filepath.Join(root, project, id)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, updatesFile), []byte(lines.String()), 0o600))
}

const testStart = 1_798_000_000_000

// open reads the session "one" after a look.
func open(t *testing.T, root string) *whole.Session {
	t.Helper()
	h := NewHistory(root)
	_, err := h.Files(true)
	require.NoError(t, err)
	s, err := read(h.paths["one"], h.paths)
	require.NoError(t, err)
	assert.Empty(t, s.Unknowns)
	return s
}

// story is what happened in a session, a line for each event.
func story(s *whole.Session) (lines []string) {
	for i := range s.Events {
		switch e := &s.Events[i]; {
		case e.Prompt != nil:
			lines = append(lines, fmt.Sprintf("asked %v %q", e.Prompt.Typed, e.Prompt.Text))
		case e.Answer != nil:
			lines = append(lines, fmt.Sprintf("%s %q %d", e.Answer.Model, e.Answer.Text, e.Answer.Tokens.Input))
		case e.Call != nil:
			lines = append(lines, fmt.Sprintf("%s %s %q", e.Call.Name, e.Call.Mark, e.Call.Output))
		case e.Compaction != nil:
			lines = append(lines, "compaction "+e.Compaction.Trigger)
		}
	}
	return lines
}

func asks(text string, index int) string {
	return fmt.Sprintf(`"user_message_chunk","content":{"type":"text","text":%q},"_meta":{"promptIndex":%d}`, text, index)
}

func answers(text string, stream int) string {
	return fmt.Sprintf(`"agent_message_chunk","content":{"type":"text","text":%q}|"promptId":"p","streamStartMs":%d`, text, testStart+stream)
}

func ends(input, calls, turns int) string {
	return fmt.Sprintf(`"turn_completed","stop_reason":"end_turn","usage":{"numTurns":%d,"modelCalls":%d,"modelUsage":{"m":{"inputTokens":%d,"modelCalls":%d}}}`,
		turns, calls, input, calls)
}

func finishes(child string) string {
	return fmt.Sprintf(`"subagent_finished","child_session_id":%q`, child)
}
func spawns(child string) string {
	return fmt.Sprintf(`"subagent_spawned","child_session_id":%q`, child)
}

func TestRead_Prompts(t *testing.T) {
	t.Parallel()
	const image = `"user_message_chunk","content":{"type":"image","data":"x"},"_meta":{"promptIndex":0}`
	for name, test := range map[string]struct{ updates, want []string }{
		"a text and an image": {[]string{asks("Look at this.", 0), image, answers("A clock.", 1)}, []string{`asked true "Look at this."`, `unknown "A clock." 0`}},
		"an image and a text": {[]string{image, asks("Look at this.", 0), answers("A clock.", 1)}, []string{`asked true "Look at this."`, `unknown "A clock." 0`}},
		"another one after a rewind": {
			[]string{asks("Old words.", 0), `"turn_completed","stop_reason":"cancelled"`, `"rewind_marker","target_prompt_index":0`, asks("New words.", 0), answers("Yes.", 1)},
			[]string{`asked true "Old words."`, `asked true "New words."`, `unknown "Yes." 0`},
		},
		"one of a program": {
			[]string{`"user_message_chunk","content":{"type":"text","text":"<system-reminder>\nThe task is done.\n</system-reminder>"},"_meta":{"promptIndex":1,"syntheticPrompt":true}`, answers("Good.", 1)},
			[]string{`asked false "The task is done."`, `unknown "Good." 0`},
		},
		"a command of Grok": {
			[]string{asks("Fix it.", 0), answers("Done.", 1), ends(100, 1, 1), `"user_message_chunk","content":{"type":"text","text":"/help"},"_meta":{"hostTurn":true}`, `"turn_completed"`},
			[]string{`asked true "Fix it."`, `m "Done." 100`},
		},
		"compactions": {
			[]string{
				asks("Fix it.", 0), `"auto_compact_completed","tokens_before":9`, answers("Done.", 1), `"auto_compact_completed","tokens_before":8`,
				`"user_message_chunk","content":{"type":"text","text":"/compact"},"_meta":{"hostTurn":true}`,
			},
			[]string{`asked true "Fix it."`, "compaction auto", `unknown "Done." 0`, "compaction manual"},
		},
		"an error": {
			[]string{asks("Fix it.", 0), `"turn_completed","prompt_id":"p","stop_reason":"error","agent_result":"No more use\nprivate"`},
			[]string{`asked true "Fix it."`, `unknown "No more use" 0`},
		},
		"two models": {
			[]string{asks("Fix it.", 0), answers("Done.", 1), `"turn_completed","usage":{"modelUsage":{"a":{"inputTokens":5,"modelCalls":1},"b":{"inputTokens":90,"modelCalls":3}}}`},
			[]string{`asked true "Fix it."`, `b "Done." 90`, `a "" 5`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeSession(t, root, "%2Fw", "one", testStart, test.updates...)
			s := open(t, root)
			assert.Equal(t, test.want, story(s))
			assert.Equal(t, "/w", s.Folder)
		})
	}
}

// What the user types while the agent works belongs to the turn, whose tokens come at its end.
func TestRead_AMessageDuringATurn(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeSession(t, root, "%2Fw", "child", testStart+3000, asks("Count.", 0), answers("Two.", 3000), ends(1000, 1, 1))
	const message = `"user_message_chunk","content":{"type":"text","text":"The user sent a message:\n<user_query>\nalso b\n</user_query>\nGo on."%s},"_meta":{"interjection":true}`
	for _, shown := range []string{"", `,"_meta":{"displayText":"also b"}`} {
		writeSession(t, root, "%2Fw", "one", testStart, asks("Fix it.", 0), answers("First.", 1), spawns("child"), finishes("child"),
			fmt.Sprintf(message, shown), answers("End.", 5000)+`,"turnStartMs":`+fmt.Sprint(testStart), ends(3300, 3, 2))
		s := open(t, root)
		assert.Equal(t, []string{`asked true "Fix it."`, `m "First." 0`, `asked true "also b"`, `m "End." 2300`}, story(s))
		assert.False(t, s.Events[3].Answer.Start.Before(s.Events[2].Prompt.At))
	}
}

// Grok counts the tokens of a subagent in both sessions.
func TestRead_TokensOfSubagents(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		write func(root string)
		want  string
	}{
		"in another folder": {func(root string) {
			writeSession(t, root, "%2Felse", "child", testStart+2000, asks("Count.", 0), answers("Two.", 1), ends(1000, 1, 1))
		}, "2100"},
		"that goes on from another one": {func(root string) {
			writeSession(t, root, "%2Fw", "child", testStart-10_000, asks("Count.", 0), ends(700, 1, 1), asks("More.", 1), `"plan"`, `"plan"`, `"plan"`, `"plan"`, `"plan"`,
				`"plan"`, `"plan"`, `"plan"`, `"plan"`, ends(1000, 1, 1))
		}, "2100"},
		"whose files are gone": {func(string) {}, "3100"},
		"with more than the turn": {func(root string) {
			writeSession(t, root, "%2Fw", "child", testStart+2000, asks("Count.", 0), ends(1000, 5, 5))
		}, "3100"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			test.write(root)
			writeSession(t, root, "%2Fw", "one", testStart, asks("Fix it.", 0), answers("First.", 1), spawns("child"), finishes("child"), answers("End.", 5), ends(3100, 3, 2))
			assert.Equal(t, `m "End." `+test.want, story(open(t, root))[2])
		})
	}
}

func TestRead_Results(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct{ status, text, raw, want string }{
		"right":          {"completed", "a.go", `{"type":"Bash","exit_code":0}`, `ok "a.go"`},
		"wrong":          {"completed", "no", `{"type":"Bash","exit_code":2}`, `error "no"`},
		"by a hook":      {"failed", "Tool call denied by pre-tool hook", `null`, `hook_blocked "Tool call denied by pre-tool hook"`},
		"by a rule":      {"failed", "Denied by permission policy: x", `null`, `denied "Denied by permission policy: x"`},
		"by the user":    {"failed", "User cancelled the call", `null`, `interrupted "User cancelled the call"`},
		"never ran":      {"failed", "Tool `run_terminal_command` failed: no shell", `null`, "no_result \"Tool `run_terminal_command` failed: no shell\""},
		"not yet at end": {"in_progress", "a", `null`, ` ""`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeSession(t, root, "%2Fw", "one", testStart, asks("Look.", 0), answers("Yes.", 1),
				`"tool_call","toolCallId":"c","title":"run_terminal_command","rawInput":{"command":"ls"}|"promptId":"p","streamStartMs":`+fmt.Sprint(testStart+1),
				fmt.Sprintf(`"tool_call_update","toolCallId":"c","status":%q,"content":[{"type":"content","content":{"type":"text","text":%q}}],"rawOutput":%s`, test.status, test.text, test.raw))
			assert.Equal(t, "run_terminal_command "+test.want, story(open(t, root))[2])
		})
	}
}

func TestRead_ACommandInTheBackground(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	start := []string{
		asks("Serve it.", 0), answers("Yes.", 1),
		`"tool_call","toolCallId":"c","title":"run_terminal_command","rawInput":{"command":"serve"}|"promptId":"p","streamStartMs":` + fmt.Sprint(testStart+1),
		`"tool_call_update","toolCallId":"c","status":"completed","rawOutput":{"type":"BackgroundTaskStarted","task_id":"t"}`,
	}
	writeSession(t, root, "%2Fw", "one", testStart, start...)
	assert.Equal(t, `run_terminal_command no_result ""`, story(open(t, root))[2])
	writeSession(t, root, "%2Fw", "one", testStart, append(slices.Clone(start), `"task_completed","task_snapshot":{"task_id":"t","output":"port in use","exit_code":1}`)...)
	assert.Equal(t, `run_terminal_command error "port in use"`, story(open(t, root))[2])
}
