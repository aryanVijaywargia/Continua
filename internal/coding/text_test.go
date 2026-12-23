package coding

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

// A secret can lie across every place where a long text is cut: none of its parts is stored.
func TestClean_ASecretAtEachPlace(t *testing.T) {
	t.Parallel()
	key := "sk" + "_live_" + strings.Repeat("a1b2c3", 6)
	const size = 100 << 10
	filler := strings.Repeat("a line of output\n", size/17)
	for at := 0; at <= len(filler); at += 7 {
		// All places near a cut, and some of the others.
		near := false
		for _, cut := range []int{
			dataLimit - dataLimit/4, dataLimit - dataLimit/4 + cutMargin,
			len(filler) - dataLimit/4, len(filler) - dataLimit/4 - cutMargin,
		} {
			near = near || max(at-cut, cut-at) < 100
		}
		if !near && at%(7*512) != 0 {
			continue
		}
		c := clean(agentlog.Output, filler[:at]+" "+key+" "+filler[at:])
		assert.NotContains(t, c.text, "live_", "at %d", at)
		assert.NotContains(t, c.text, key[len(key)-12:], "at %d", at)
		assert.True(t, c.cut)
		assert.Equal(t, int64(len(filler)+len(key)+2), c.originalBytes)
		assert.Less(t, len(c.text), dataLimit+100)
	}
}

func TestClean_CutsTheMiddle(t *testing.T) {
	t.Parallel()
	text := "start" + strings.Repeat("é", 50<<10) + "end"
	c := clean(agentlog.Output, text)
	assert.True(t, strings.HasPrefix(c.text, "starté"))
	assert.True(t, strings.HasSuffix(c.text, "éend"))
	assert.Regexp(t, `é\n\[\.\.\. \d+ bytes left out \.\.\.\]\né`, c.text)
	assert.True(t, utf8.ValidString(c.text))

	short := clean(agentlog.Output, "short\x00\xff")
	assert.Equal(t, cleanText{text: "short\x00\uFFFD", originalBytes: 9}, short)
}

func TestClean_ATitleIsTheTextInsideTags(t *testing.T) {
	for text, want := range map[string]string{
		"<task>\nSort the ships\nby name\n</task>":                         "Sort the ships",
		"<context a=\"b\"></context>\n<job>\n<step>Sort</step></job>\nnow": "Sort",
		"<div> is not in the middle":                                       "<div> is not in the middle",
		"<job id=\"1\"><!-- a\nnote --><of n=\"2\"/>\nSort</job>":          "Sort",
		"<Row/> does not show, why?":                                       "<Row/> does not show, why?",
		"<Row/>\nWhy?":                                                     "<Row/>",
		"<!-- a --> is left in the page":                                   "<!-- a --> is left in the page",
		"<div>Hello</div> is not in the middle":                            "<div>Hello</div> is not in the middle",
		"<br/>":                                                            "<br/>",
		"<br></br>":                                                        "<br></br>",
		"Why does <b>this</b> fail?":                                       "Why does <b>this</b> fail?",
		"<a> or <b>":                                                       "<a> or <b>",
	} {
		assert.Equal(t, want, clean(agentlog.Title, text).text)
		assert.Equal(t, want, oneLine(text))
	}
	assert.Equal(t, "Sort the ships", oneLine("<task>\nSort the ships\n"+strings.Repeat("by name\n", 200)), "the end is cut")
	assert.Equal(t, "<task>echo</task>", clean(agentlog.StepTitle, "<task>echo</task>").text)
}

// A program that writes a prompt between tags escapes some characters in it, and a title
// can have them too.
func TestSessions_TitleWithEscapes(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"<task>\nDon&#39;t show &quot;a &lt; b &amp;&amp; c&quot;\n</task>": `Don't show "a < b && c"`,
		"Don&#039;t &#x3C;b&#x3e;":                          "Don't <b>",
		strings.Repeat("it&#39;s ", 60):                     strings.Repeat("it's ", 60)[:199] + "…",
		"Try password=&quot;" + "hunter2" + "abc&quot; now": "",
		"What does &amp;lt; mean?":                          "What does &lt; mean?",
		"Open /list?a=1&copy=2&lt=3 & wait":                 "Open /list?a=1&copy=2&lt=3 & wait",
	} {
		db := openTestDB(t)
		titled, prompted := newHistory("/home/dev/shop", start).prompt("x").answer(1), newHistory("/home/dev/shop", start).prompt(text).answer(1)
		titled.Texts = append(titled.Texts, agentlog.Text{Role: agentlog.Title, At: start, Text: text})
		storeAll(t, db, titled, prompted)
		page, err := db.Sessions(context.Background(), &SessionQuery{Limit: 10})
		require.NoError(t, err)
		require.Len(t, page.Sessions, 2)
		titles := []string{page.Sessions[0].Title, page.Sessions[1].Title}
		if want == "" {
			assert.NotContains(t, strings.Join(titles, " "), "hunter2")
			continue
		}
		assert.Contains(t, titles, want)
		for _, title := range titles { // The stored title was cut before.
			start, cut := strings.CutSuffix(title, "…")
			assert.True(t, title == want || cut && strings.HasPrefix(want, start), title)
		}
	}
	assert.Equal(t, strings.Repeat("a", 197)+"…", sessionTitle(clean(agentlog.Title, strings.Repeat("a", 197)+"&#39;s more").text))
}

func TestClean_ATitleIsOneShortLine(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "go test ./...", clean(agentlog.StepTitle, "\n  go   test ./...\n| tail").text)
	long := clean(agentlog.Title, strings.Repeat("ü", 300)).text
	assert.Equal(t, strings.Repeat("ü", titleLimit-1)+"…", long)
	assert.Equal(t, strings.Repeat("ü", titleLimit), clean(agentlog.Title, strings.Repeat("ü", titleLimit)).text)
}

func TestAdd_KeepsTheLimit(t *testing.T) {
	t.Parallel()
	sum := cleanAnswer("one").add(cleanAnswer("two"), proseLimit)
	assert.Equal(t, cleanText{text: "one\n\ntwo", originalBytes: 6}, sum)
	for range 4 {
		sum = sum.add(cleanAnswer(strings.Repeat("x", 60<<10)), proseLimit)
	}
	assert.True(t, sum.cut)
	assert.Less(t, len(sum.text), proseLimit+100)
	assert.Equal(t, int64(6+4*(60<<10)), sum.originalBytes)
}
