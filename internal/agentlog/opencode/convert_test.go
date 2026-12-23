package opencode

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

// A text that nobody typed is a request only when the model answers it and was not at work.
func TestConverter_NotTyped(t *testing.T) {
	t.Parallel()
	type row struct{ kind, data, text string }
	const (
		done  = `{"role":"assistant","finish":"stop"}`
		goes  = `{"role":"assistant","finish":"tool-calls"}`
		user  = `{"role":"user"}`
		typed = `{"type":"text","text":"typed"}`
		added = `{"type":"text","text":"added","synthetic":true}`
	)
	synthetic := func(text string) row { return row{"synthetic", `{"text":"` + text + `"}`, ""} }
	person := row{"user", `{"text":"typed"}`, ""}
	for name, test := range map[string]struct {
		rows []row
		want []string
	}{
		"at the start":           {[]row{synthetic("added"), {"assistant", goes, ""}, {"assistant", done, ""}}, []string{"added"}},
		"after an answer":        {[]row{person, {"assistant", done, ""}, synthetic("added"), {"assistant", done, ""}}, []string{"typed", "added"}},
		"after a stop":           {[]row{person, {"assistant", goes, ""}, {"idle", `{}`, ""}, synthetic("added"), {"assistant", done, ""}}, []string{"typed", "added"}},
		"during the work":        {[]row{person, {"assistant", goes, ""}, synthetic("added"), {"assistant", done, ""}}, []string{"typed"}},
		"without an answer":      {[]row{synthetic("added"), person, {"assistant", done, ""}}, []string{"typed"}},
		"a note of OpenCode":     {[]row{person, {"assistant", done, ""}, synthetic("<background-result>"), {"assistant", done, ""}}, []string{"typed"}},
		"1.x, at the start":      {[]row{{"", user, added}, {"", done, ""}}, []string{"added"}},
		"1.x, beside a text":     {[]row{{"", user, typed}, {"", done, ""}, {"", user, added}, {"", done, ""}}, []string{"typed", "added"}},
		"1.x, after a summary":   {[]row{{"", user, typed}, {"", `{"role":"assistant","finish":"stop","summary":true}`, ""}, {"", user, added}, {"", done, ""}}, []string{"typed"}},
		"1.x, after an error":    {[]row{{"", user, typed}, {"", `{"role":"assistant","error":{"name":"APIError"}}`, ""}, {"", user, added}, {"", done, ""}}, []string{"typed", "added"}},
		"1.x, run by the person": {[]row{{"", user, `{"type":"text","text":"` + executedByUser + `","synthetic":true}`}, {"", done, ""}}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newConverter(&session{}, nil)
			for i, r := range test.rows {
				m := &message{id: string(rune('a' + i)), kind: r.kind, at: int64(i + 1), data: json.RawMessage(r.data)}
				var parts []part
				if r.text != "" {
					parts = append(parts, part{data: json.RawMessage(r.text)})
				}
				if r.kind == "" {
					c.oldMessage(m, parts)
				} else {
					c.newMessage(m, parts)
				}
			}
			var got []string
			for _, event := range c.finish().Events {
				if p := event.Prompt; p != nil {
					got = append(got, p.Text)
					assert.Equal(t, p.Text == "typed", p.Typed)
				}
			}
			assert.Equal(t, test.want, got)
		})
	}
}

// In 2.x the summary of a compaction is a text, and in 1.x a mark of an answer.
func TestConverter_SummaryOfACompaction(t *testing.T) {
	t.Parallel()
	c := newConverter(&session{}, nil)
	c.newMessage(&message{id: "a", kind: "compaction", at: 1, data: json.RawMessage(`{"reason":"auto","summary":"What was done.","recent":""}`)}, nil)
	s := c.finish()
	assert.Empty(t, s.Unknowns)
	assert.EqualValues(t, 1, s.Known)
	assert.Equal(t, "auto", s.Events[0].Compaction.Trigger)
}
