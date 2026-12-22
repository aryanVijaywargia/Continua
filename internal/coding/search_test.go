package coding

import (
	"context"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

// say gives the last step an output.
func (h *history) say(role agentlog.Role, text string) *history {
	h.Texts = append(h.Texts, agentlog.Text{Role: role, N: int64(len(h.Steps)), At: h.at, Text: text})
	return h
}

func (h *history) tool(name, input, output string) *history {
	return h.step(agentlog.Tool, name, time.Second, nil).say(agentlog.Input, input).say(agentlog.Output, output)
}

func search(t *testing.T, db *DB, text string) []Session {
	t.Helper()
	page, err := db.Sessions(context.Background(), &SessionQuery{Text: text, Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, len(page.Sessions), page.Total)
	return page.Sessions
}

func TestSearch(t *testing.T) {
	db := openTestDB(t)
	keepText(t, db)
	shop := newHistory("/home/dev/shop", start).
		prompt("Fix the cart").
		answer(1).say(agentlog.Output, "The Rounding is wrong.\nI change it.").
		tool("Edit", `{"file":"cart.go","new":"say(\"100% sure\")\n\treturn a_b"}`, "done, 100% of C:\\temp").
		prompt("Now the rounding of the tax, für Köln").
		tool("Grep", `{"pattern":"rounding"}`, "no rounding here").
		tool("Read", `{"file":"C:\\temp\\new.txt"}`, "read").
		tool("Bash", `{"command":"make\u0020it \"so\"","description":"d"}`, "made")
	store(t, db, mainFile("shop"), &shop.Batch)
	child := newHistory("/home/dev/shop", start.Add(time.Minute)).
		prompt("Look at zebra").answer(1).say(agentlog.Output, "A zebra is there.")
	source := subagentFile("shop")
	source.Subagent = &agentlog.Subagent{ID: "child", Name: "Explore", Task: "zebra"}
	store(t, db, source, &child.Batch)
	site := newHistory("/home/dev/site", start.Add(time.Hour)).prompt("Say hello").answer(1).say(agentlog.Output, "Hello, shop.")
	store(t, db, mainFile("site"), &site.Batch)

	tests := []struct {
		text     string
		sessions []string
		total    int
		role     agentlog.Role
		// line is the best place in the first session.
		before, found, after string
	}{
		{"rounding", []string{"shop"}, 4, agentlog.Prompt, "Now the ", "rounding", " of the tax, für Köln"},
		{"ROUNDING IS", []string{"shop"}, 1, agentlog.Output, "The ", "Rounding is", " wrong. I change it."},
		{"wrong.\nI", []string{"shop"}, 1, agentlog.Output, "The Rounding is ", "wrong. I", " change it."},
		{`say("100% sure")`, []string{"shop"}, 1, agentlog.Input, `{"file":"cart.go","new":"`, `say("100% sure")`, ` return a_b"}`},
		{"100% of", []string{"shop"}, 1, agentlog.Output, "done, ", "100% of", ` C:\temp`},
		{`of c:\temp`, []string{"shop"}, 1, agentlog.Output, "done, 100% ", `of C:\temp`, ""},
		{"100_ of", nil, 0, "", "", "", ""},
		{"a_b", []string{"shop"}, 1, agentlog.Input, `{"file":"cart.go","new":"say("100% sure") return `, "a_b", `"}`},
		{"a.b", nil, 0, "", "", "", ""},
		{"köln", []string{"shop"}, 1, agentlog.Prompt, "Now the rounding of the tax, für ", "Köln", ""},
		{`\new`, []string{"shop"}, 1, agentlog.Input, `{"file":"C:\temp`, `\new`, `.txt"}`},
		{`"so"`, []string{"shop"}, 1, agentlog.Input, `make\u0020it `, `"so"`, `","description":"d"}`},
		{"zebra", []string{"shop"}, 1, agentlog.Output, "A ", "zebra", " is there."},
		// The newest session first, and the second one has the text only in its repository.
		{"shop", []string{"site", "shop"}, 1, agentlog.Output, "Hello, ", "shop", "."},
		{"nothing like this", nil, 0, "", "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			sessions := search(t, db, tt.text)
			assert.Equal(t, tt.sessions, idsOf(sessions))
			if tt.sessions == nil {
				return
			}
			found := sessions[0].Found
			require.NotNil(t, found)
			assert.Equal(t, tt.total, found.Total)
			best := found.Best
			assert.Equal(t, []string{string(tt.role), tt.before, tt.found, tt.after}, []string{string(best.Role), best.Before, best.Text, best.After})
			for _, session := range sessions[1:] {
				assert.Nil(t, session.Found)
			}

			matches, total, err := db.Matches(context.Background(), sessions[0].ID, tt.text, 10)
			require.NoError(t, err)
			assert.Equal(t, tt.total, total)
			assert.Contains(t, matches, best)
		})
	}

	zebra := search(t, db, "zebra")[0].Found.Best
	assert.Equal(t, &StepRef{ID: zebra.Step.ID, SessionID: "shop", SubagentID: "child", Seq: 1}, zebra.Step)
	assert.Nil(t, search(t, db, "")[0].Found)

	matches, total, err := db.Matches(context.Background(), "shop", "rounding", 3)
	require.NoError(t, err)
	assert.Equal(t, 4, total)
	require.Len(t, matches, 3)
	assert.Equal(t, int64(1), matches[0].Step.Seq)
	assert.Equal(t, int64(2), matches[1].Request)
	assert.Equal(t, "Grep", matches[2].Name)
	_, _, err = db.Matches(context.Background(), "gone", "rounding", 3)
	assert.ErrorIs(t, err, ErrNotFound)
}

// A copy of a text is found once, in the session that owns it.
func TestSearch_InheritedText(t *testing.T) {
	db := openTestDB(t)
	keepText(t, db)
	first := newHistory("/home/dev/shop", start).prompt("Fix the cart").answer(1).say(agentlog.Output, "The zebra.")
	store(t, db, mainFile("first"), &first.Batch)
	again := *first
	again.Requests = append([]agentlog.Request{}, first.Requests...)
	again.answer(1).say(agentlog.Output, "One more zebra.")
	store(t, db, mainFile("second"), &again.Batch)

	for _, session := range search(t, db, "zebra") {
		assert.Equal(t, 1, session.Found.Total, session.ID)
	}
	assert.Equal(t, []string{"first"}, idsOf(search(t, db, "the zebra")))
}

func TestSearch_HiddenText(t *testing.T) {
	db := openTestDB(t)
	keepText(t, db)
	storeWorkday(t, db)
	require.NotEmpty(t, search(t, db, "make deploy"))
	require.NoError(t, db.ChangeSettings(context.Background(), SettingsChange{HideText: ptr(true)}))
	assert.Empty(t, search(t, db, "make deploy"))
	assert.Empty(t, search(t, db, "hello"))
}

func FuzzNeedle(f *testing.F) {
	f.Add(`{"a":"\"x\\n\u00e4"}`, `"x`)
	f.Add(strings.Repeat("ä", 200)+"x"+strings.Repeat("😀", 100), "X")
	f.Fuzz(func(t *testing.T, text, part string) {
		text, part = strings.ToValidUTF8(text, "?"), strings.ToValidUTF8(part, "?")
		n := needleOf(part)
		for _, role := range []agentlog.Role{agentlog.Input, agentlog.Output} {
			before, found, after := n.around(role, text)
			assert.True(t, utf8.ValidString(before+found+after))
			if strings.Contains(text, part) && strings.TrimSpace(part) != "" {
				assert.NotEmpty(t, found)
			}
		}
	})
}

// The text can go between the look for the places and the look at them.
func TestSearch_TextThatIsGone(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	keepText(t, db)
	shop := newHistory("/home/dev/shop", start).prompt("A zebra").answer(1).say(agentlog.Output, "The zebra.")
	store(t, db, mainFile("shop"), &shop.Batch)
	found, err := db.searchSessions(ctx, "zebra")
	require.NoError(t, err)
	sessions := search(t, db, "zebra")
	require.NoError(t, db.ChangeSettings(ctx, SettingsChange{HideText: ptr(true)}))
	sessions[0].Found = nil
	require.NoError(t, db.addFound(ctx, sessions, "zebra", found))
	assert.Nil(t, sessions[0].Found)
}
