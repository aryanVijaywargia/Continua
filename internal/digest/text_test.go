package digest

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPayloadText(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, raw, want string
	}{
		{name: "string", raw: `"line one\nline \"two\""`, want: "line one\nline \"two\""},
		{name: "object keeps its key order and escapes", raw: `{"role":"user","n":1.50,"text":"a<b"}`, want: "{\n  \"role\": \"user\",\n  \"n\": 1.50,\n  \"text\": \"a<b\"\n}"},
		{name: "null", raw: `null`, want: "null"},
		{
			name: "the escapes of json.Marshal are decoded",
			raw:  `["\u003cb\u003e \u0026 \u2028\u2029", "kept: \\u003c \u0001"]`,
			want: "[\n  \"<b> & \u2028\u2029\",\n  \"kept: \\\\u003c \\u0001\"\n]",
		},
		{
			name: "deep nesting is not indented",
			raw:  strings.Repeat("[", 60) + ` "]" ` + strings.Repeat("]", 60),
			want: strings.Repeat("[", 60) + `"]"` + strings.Repeat("]", 60),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := PayloadText(json.RawMessage(tt.raw))
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestResolvePath(t *testing.T) {
	t.Parallel()
	doc := json.RawMessage(`{
		"output":{"choices":[{"message":{"content":"hi"}},{"message":null}]},
		"metadata":{"gen_ai.request.model":"m1","gen_ai":{"system":"s1"},"a.b":{"x":1},"a":{"b":{"y":2}}}
	}`)
	tests := []struct {
		path, want string
	}{
		{path: "output.choices.0.message.content", want: `"hi"`},
		{path: "output.choices.1", want: `{"message":null}`},
		{path: "output.choices.2", want: ""},
		{path: "output.choices.first", want: ""},
		{path: "output.missing", want: ""},
		{path: "output.choices.1.message.content", want: ""},
		{path: "output.choices.0.message.content.0", want: ""},
		{path: "metadata.gen_ai.request.model", want: `"m1"`},
		{path: "metadata.gen_ai.system", want: `"s1"`},
		{path: "metadata.a.b", want: `{"x":1}`},
		{path: "metadata.a.b.y", want: "2"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			t.Parallel()
			got, err := ResolvePath(doc, tt.path)
			if tt.want == "" {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.JSONEq(t, tt.want, string(got))
		})
	}
}

func TestWindowOf(t *testing.T) {
	t.Parallel()
	next := func(n int) *int { return &n }
	tests := []struct {
		name                       string
		offset, maxChars, maxBytes int
		want                       Window
	}{
		{name: "start", offset: 0, maxChars: 4, maxBytes: 100, want: Window{Text: "héll", Offset: 0, TotalChars: 7, NextOffset: next(4)}},
		{name: "end", offset: 4, maxChars: 4, maxBytes: 100, want: Window{Text: "o😀!", Offset: 4, TotalChars: 7}},
		{name: "past the end", offset: 9, maxChars: 4, maxBytes: 100, want: Window{Text: "", Offset: 9, TotalChars: 7}},
		{name: "byte limit", offset: 1, maxChars: 4, maxBytes: 3, want: Window{Text: "él", Offset: 1, TotalChars: 7, NextOffset: next(3)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, WindowOf("héllo😀!", nil, tt.offset, tt.maxChars, tt.maxBytes))
		})
	}
}

// The length of a placeholder does not change the offsets around it, and no window cuts it.
func TestWindowOf_CountsAnAtomAsOneCharacter(t *testing.T) {
	t.Parallel()
	for _, atom := range []string{"[EMAIL_9]", "[EMAIL_10]"} {
		text := "é " + atom + atom + " to"
		second := len("é ") + len(atom)
		atoms := [][]int{{second - len(atom), second}, {second, second + len(atom)}}

		assert.Equal(t, 7, WindowOf(text, atoms, 0, 100, 1000).TotalChars)
		for size := 1; size <= 7; size++ {
			read := ""
			for offset := new(int); offset != nil; {
				window := WindowOf(text, atoms, *offset, size, 1000)
				assert.Equal(t, strings.Count(window.Text, "["), strings.Count(window.Text, "]"), window.Text)
				read += window.Text
				offset = window.NextOffset
			}
			assert.Equal(t, text, read)
		}
		matches, _ := FindMatches(context.Background(), regexp.MustCompile(`AIL|to`), text, atoms, 5)
		assert.Equal(t, []int{2, 3, 5}, []int{matches[0].Offset, matches[1].Offset, matches[2].Offset})
		assert.Equal(t, "to", WindowOf(text, atoms, matches[2].Offset, 100, 1000).Text)
	}
}

func TestGrep(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 500) + "ERROR one" + strings.Repeat("b", 500) + "ERROR two" + strings.Repeat("c", 500)
	tests := []struct {
		name, text, pattern, want string
	}{
		{name: "matching lines", text: "ok\n  error: x\nok\nerror: y", pattern: "error", want: "  error: x\nerror: y"},
		{name: "no match", text: "ok", pattern: "error", want: ""},
		{
			name: "long line", text: long, pattern: "ERROR one",
			want: "…" + strings.Repeat("a", grepContext) + "ERROR one" + strings.Repeat("b", grepContext) + "…",
		},
		{
			name: "near matches on a long line share a segment", text: "x" + strings.Repeat("y", 300) + "EE" + strings.Repeat("z", 300), pattern: "E",
			want: "…" + strings.Repeat("y", grepContext) + "EE" + strings.Repeat("z", grepContext) + "…",
		},
		{name: "bytes that are not UTF-8", text: strings.Repeat("\x80", 1000), pattern: ".", want: strings.Repeat("\x80", 1000)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, complete := Grep(context.Background(), regexp.MustCompile(tt.pattern), tt.text)
			assert.Equal(t, tt.want, got)
			assert.True(t, complete)
		})
	}
}

// expiringContext ends after its Err has reported no error a number of times, as a
// deadline that passes in the middle of a search.
type expiringContext struct {
	context.Context
	checks int
}

func (c *expiringContext) Err() error {
	if c.checks == 0 {
		return context.DeadlineExceeded
	}
	c.checks--
	return nil
}

func TestSearch_StopsInsideATextWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	re := regexp.MustCompile("hit")
	text := "hit 1\nhit 2\nhit 3\nhit 4\nhit 5"
	tests := []struct {
		checks       int
		wantGrep     string
		wantMatches  int
		wantComplete bool
	}{
		{checks: 0, wantGrep: "", wantMatches: 0},
		{checks: 2, wantGrep: "hit 1\nhit 2", wantMatches: 2},
		{checks: 4, wantGrep: text, wantMatches: 5, wantComplete: true},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("after %d checks", tt.checks), func(t *testing.T) {
			t.Parallel()
			got, complete := Grep(&expiringContext{Context: context.Background(), checks: tt.checks}, re, text)
			assert.Equal(t, tt.wantGrep, got)
			assert.Equal(t, tt.wantComplete, complete)

			matches, complete := FindMatches(&expiringContext{Context: context.Background(), checks: tt.checks}, re, text, nil, 50)
			assert.Len(t, matches, tt.wantMatches)
			assert.Equal(t, tt.wantComplete, complete)
		})
	}
}

func TestFindMatches(t *testing.T) {
	t.Parallel()
	text := "{\n  \"é\": \"" + strings.Repeat("x", 100) + " timeout after 30s\",\n  \"next\": \"timeout\"\n}"

	ctx := context.Background()

	matches, complete := FindMatches(ctx, regexp.MustCompile("timeout"), text, nil, 1)

	assert.True(t, complete)
	require.Len(t, matches, 1)
	assert.Equal(t, strings.Index(text, "timeout")-1, matches[0].Offset, "the offset counts é as one character")
	assert.Equal(t, "…"+strings.Repeat("x", 80-1)+" timeout after 30s\", \"next\": \"timeout\" }", matches[0].Snippet)
	matches, _ = FindMatches(ctx, regexp.MustCompile("timeout"), text, nil, 5)
	assert.Len(t, matches, 2)
	matches, _ = FindMatches(ctx, regexp.MustCompile("nothing"), text, nil, 5)
	assert.Empty(t, matches)

	long := strings.Repeat("é", maxSearchBytes) + "timeout"
	matches, complete = FindMatches(ctx, regexp.MustCompile("timeout"), long, nil, 5)
	assert.Empty(t, matches)
	assert.False(t, complete, "a text over the limit is not searched to its end")
	_, complete = Grep(ctx, regexp.MustCompile("timeout"), long)
	assert.False(t, complete)
}

func TestCompilePattern(t *testing.T) {
	t.Parallel()
	re, err := CompilePattern("^two$")
	require.NoError(t, err)
	assert.Equal(t, []int{4, 7}, re.FindStringIndex("one\ntwo\nthree"), "^ and $ match at line starts and ends")

	for name, tt := range map[string]struct{ pattern, wantErr string }{
		"syntax error": {pattern: "(", wantErr: "error parsing regexp: missing closing ): `(`"},
		"too long":     {pattern: strings.Repeat("a", 501), wantErr: "the pattern is longer than 500 characters"},
		"too complex":  {pattern: ".{0,1000}.{0,1000}x", wantErr: "the pattern is too complex: use smaller repeat counts"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := CompilePattern(tt.pattern)
			assert.EqualError(t, err, tt.wantErr)
		})
	}
}
