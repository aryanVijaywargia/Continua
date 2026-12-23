package cursor

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentlog/readtest"
	"github.com/continua-ai/continua/internal/agentlog/samplekit"
	"github.com/continua-ai/continua/internal/agentlog/whole"
)

func TestHistory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, samplekit.WriteCursor(dir, samplekit.Options{}))
	readtest.Same(t, "sample", NewHistory(filepath.Join(dir, "cursor", "projects")))
}

// write writes a transcript of a project and returns its path.
func write(t *testing.T, root, project, id string, lines ...string) string {
	t.Helper()
	name := filepath.Join(root, project, transcripts, id, id+suffix)
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o700))
	require.NoError(t, os.WriteFile(name, []byte(strings.Join(lines, "\n")+"\n"), 0o600))
	return name
}

func said(role, text string) string {
	return fmt.Sprintf(`{"role":%q,"message":{"content":[{"type":"text","text":%q}]}}`, role, text)
}

func called(tool, input string) string {
	return fmt.Sprintf(`{"role":"assistant","message":{"content":[{"type":"tool_use","name":%q,"input":%s}]}}`, tool, input)
}

func prompts(s *whole.Session) (found []string) {
	for i := range s.Events {
		if p := s.Events[i].Prompt; p != nil {
			found = append(found, fmt.Sprint(p.Typed, " ", p.Text))
		}
	}
	return found
}

func TestRead_WhatTheUserTyped(t *testing.T) {
	t.Parallel()
	asks := func(text string) string { return said("user", "<user_query>\n"+text+"\n</user_query>") }
	for name, test := range map[string]struct{ lines, want []string }{
		"marked": {[]string{said("user", "Some context."), asks("Fix <b>it</b>."), said("assistant", "Done.")}, []string{"true Fix <b>it</b>."}},
		"by Cursor": {
			[]string{asks("Fix it."), said("assistant", "It runs."), said("user", "The task is done. Go on."), said("assistant", "Done."), said("user", "Nobody answers.")},
			[]string{"true Fix it.", "false The task is done. Go on."},
		},
		"only context":     {[]string{asks("Fix it."), said("assistant", "Yes."), said("user", "<system_reminder>x</system_reminder>"), said("assistant", "Done.")}, []string{"true Fix it."}},
		"an older version": {[]string{said("user", "Fix <b>it</b>."), said("user", "Now.")}, []string{"true Fix <b>it</b>.", "true Now."}},
		"a text alone":     {[]string{`{"role":"user","message":{"content":"Fix it."}}`}, []string{"true Fix it."}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, err := read(write(t, t.TempDir(), "p", "one", test.lines...), "", summary{})
			require.NoError(t, err)
			assert.Equal(t, test.want, prompts(s))
			assert.Empty(t, s.Unknowns)
		})
	}
}

func TestRead_OtherLines(t *testing.T) {
	t.Parallel()
	s, err := read(write(t, t.TempDir(), "p", "one",
		said("user", "Fix it."), said("assistant", "I think.\n\n[REDACTED]\n[REDACTED]"), `{"type":"turn_ended","status":"error","error":"No more use\nprivate"}`,
		`{"type":"metadata","metadata":{"overview":"x"}}`, `{"type":"new"}`, `{"role":"assistant","message":{"content":[{"type":"image"}]}}`,
	), "", summary{})
	require.NoError(t, err)
	assert.Equal(t, "I think.", s.Events[1].Answer.Text)
	assert.Equal(t, "No more use", s.Events[2].Answer.Text)
	assert.Equal(t, []agentlog.Unknown{{Level: agentlog.RecordType, Name: "new", Count: 1}, {Level: agentlog.BlockType, Name: "image", Count: 1}}, s.Unknowns)
}

// One prompt that several models get at once is not a copy, and a session that goes on from another one is.
func TestRead_Copies(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	asks := func(text string) string {
		return said("user", "<timestamp>Tuesday, Jun 2, 2026, 11:20 AM (UTC+8)</timestamp>\n<user_query>"+text+"</user_query>")
	}
	copies := func(id string, lines ...string) (found []string) {
		s, err := read(write(t, root, "p", id, lines...), "", summary{})
		require.NoError(t, err)
		for i := range s.Events {
			if e := &s.Events[i]; e.Prompt != nil {
				found = append(found, e.Prompt.Copy)
			} else if e.Answer != nil {
				found = append(found, e.Answer.Copy)
			}
		}
		return found
	}
	one := copies("one", asks("Fix it."), said("assistant", "Done."), `{"type":"turn_ended","status":"success"}`, asks("Go on."), said("assistant", "Yes."))
	fork := copies("fork", asks("Fix it."), said("assistant", "Done."), asks("Stop."), said("assistant", "Yes."))
	other := copies("other", asks("Fix it."), said("assistant", "It is done."))
	assert.Equal(t, one[:2], fork[:2])
	assert.NotContains(t, one, fork[2])
	assert.NotContains(t, one, fork[3], "the same words after another prompt")
	assert.NotContains(t, one, other[0])
	assert.Equal(t, []string{"", ""}, copies("untimed", said("user", "Fix it."), said("assistant", "Done.")))
}

func TestTimeOf(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"Tuesday, Jun 2, 2026, 11:20 AM (UTC+8)":      "2026-06-02T03:20:00Z",
		"Tuesday, Jun 2, 2026, 12:05 AM (UTC-3:30)":   "2026-06-02T03:35:00Z",
		"Tuesday, Jun 2, 2026, 23:05 (UTC)":           "2026-06-02T23:05:00Z",
		"Dienstag, 2. Juni 2026 um 11:20 Uhr (UTC+2)": "0001-01-01T00:00:00Z",
		"Tuesday, Foo 2, 2026, 11:20 AM (UTC+8)":      "0001-01-01T00:00:00Z",
	} {
		assert.Equal(t, want, timeOf("<timestamp>"+text+"</timestamp>").Format(time.RFC3339), text)
	}
}

// Cursor has only a name for the folder of the user, which can be that of more than one.
func TestAbove(t *testing.T) {
	t.Parallel()
	for file, want := range map[string]string{
		"/home/u/my_app.v2/a.go":     "/home/u/my_app.v2",
		"/home/u/my_app.v2":          "/home/u/my_app.v2",
		"/home//u/my-app/v2/a.go":    "/home/u/my-app/v2",
		"/home/u/my/app/v2/*":        "/home/u/my/app/v2",
		"/home/u/my/app/v2*":         "",
		"/home/u/my-app-v2.":         "",
		"/home/u/my-app-v2-old/a.go": "",
		"home/u/my-app-v2/a.go":      "",
		`C:\home\u\my-app-v2\a.go`:   "",
	} {
		assert.Equal(t, want, above(file, "home-u-my-app-v2"), file)
	}
	assert.Equal(t, `C:\Users\kim\app`, above(`C:\Users\kim\app\a.go`, "c-Users-kim-app"))
	assert.Equal(t, `c:/Users/kim/app`, above(`c:/Users/kim/app/a.go`, "c-Users-kim-app"))
}

func TestWhere(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const project = "Users-kim-my-app"
	chat := write(t, root, project, "a-chat", said("user", "Hello"), said("assistant", "Look at /Users/kim/my/app/x."),
		called("Task", `{"prompt":"Look at /Users/kim/my-app. Find the tests."}`))
	h := NewHistory(root)
	list := func() (where string, size int64) {
		files, err := h.Files(true)
		require.NoError(t, err)
		for i := range files {
			if files[i].Path == chat {
				where, err = h.Where(&files[i])
				require.NoError(t, err)
				return where, files[i].Size
			}
		}
		require.Fail(t, "the chat is not listed")
		return "", 0
	}
	where, before := list()
	assert.Empty(t, where, "a text is no proof")
	_, same := list()
	assert.Equal(t, before, same)

	require.NoError(t, os.MkdirAll(filepath.Join(root, project, transcripts, "bad"+suffix), 0o700))
	write(t, root, project, "work", called("Shell", `{"command":"cd /tmp && cat '/Users/kim/my_app/a.go'"}`))
	where, after := list()
	assert.Equal(t, "/Users/kim/my_app", where, "another session of the project says it")
	assert.NotEqual(t, before, after, "so the chat is read again")
	write(t, root, project, "a-first", called("Read", `{"path":"/Users/kim/my-app/a.go"}`))
	where, _ = list()
	assert.Equal(t, "/Users/kim/my_app", where, "the first answer stays")
}

// Cursor writes a session that goes on into its new place, and the old file stays.
func TestFiles_TheNewerOfTwo(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	newer := write(t, root, "p", "one", said("user", "Fix it."), said("assistant", "Done."))
	older := filepath.Join(root, "p", transcripts, "one"+suffix)
	require.NoError(t, os.WriteFile(older, []byte(said("user", "Fix it.")+"\n"), 0o600))
	past := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(older, past, past))
	files, err := NewHistory(root).Files(true)
	require.NoError(t, err)
	require.Len(t, files, 1)
	assert.Equal(t, newer, files[0].Path)
}
