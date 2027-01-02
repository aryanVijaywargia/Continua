package agent

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aryanvijaywargia/continua/internal/tools"
)

func testLedger() *ledger {
	l := newLedger()
	l.add([]tools.Ref{
		{Kind: "trace", ID: "t1", Name: "checkout"},
		{Kind: "span", TraceID: "t1", ID: "s1"},
		{Kind: "span", TraceID: "t1", ID: "shared"},
		{Kind: "span", TraceID: "t2", ID: "shared"},
		{Kind: "session", ID: "ses1"},
		{Kind: "run", TraceID: "t1", ID: "r1"},
		{Kind: "span", TraceID: "t1", ID: "[EMAIL_1]"},
		{Kind: "span", TraceID: "t1", ID: "to-[EMAIL_1]-x"},
		{Kind: "span", TraceID: "t1", ID: "task[RETRY_2]"},
	})
	return l
}

// check lets a citation of a known entity through in its full form, marks every other
// one, and leaves text that is no citation as it is.
func TestCheckCitations(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, text, want string
		cited            int
		bad              int64
	}{
		{name: "each kind", cited: 4,
			text: "a [[trace:t1]] b [[span:t1/s1]] c [[session:ses1]] d [[run:r1]].",
			want: "a [[trace:t1]] b [[span:t1/s1]] c [[session:ses1]] d [[run:r1]]."},
		{name: "spaces and case", text: "[[ Span: t1/s1 ]]", want: "[[span:t1/s1]]", cited: 1},
		{name: "a span without its trace", text: "[[span:s1]]", want: "[[span:t1/s1]]", cited: 1},
		{name: "a bare id", text: "[[ses1]]", want: "[[session:ses1]]", cited: 1},
		{name: "a span id of two traces", text: "[[span:shared]]", want: "[[unverified:span:shared]]", bad: 1},
		{name: "an unknown id", text: "see [[trace:t9]]!", want: "see [[unverified:trace:t9]]!", bad: 1},
		{name: "a known span in the wrong trace", text: "[[span:t2/s1]]", want: "[[unverified:span:t2/s1]]", bad: 1},
		{name: "a list of ids", text: "[[trace:t1, trace:t2]]", want: "[[unverified:trace:t1, trace:t2]]", bad: 1},
		{name: "a citation that never closes", text: "[[trace:t1 and more", want: "[[unverified:trace:t1 and more", bad: 1},
		{name: "a forged mark", text: "[[unverified:trace:t1]]", want: "[[unverified:trace:t1]]"},
		{name: "an id that only looks redacted and was not read", text: "[[span:t1/[SECRET_9]]]", want: "[[unverified:span:t1/[SECRET_9]]]", bad: 1},
		{name: "a made-up id beside a placeholder", text: "[[trace:made-up (see [EMAIL_1])]]", want: "[[unverified:trace:made-up (see [EMAIL_1])]]", bad: 1},
		{name: "an id with brackets", text: "[[span:t1/task[RETRY_2]]].", want: "[[span:t1/task[RETRY_2]]].", cited: 1},
		{name: "a citation in brackets", text: "[[[trace:t1]]]", want: "[[[trace:t1]]]", cited: 1},
		{name: "an id that redaction changed", text: "[[span:t1/[EMAIL_1]]] failed", want: "[[unverified:span:t1/[EMAIL_1]]] failed"},
		{name: "an id that redaction changed inside", text: "[[span:t1/to-[EMAIL_1]-x]]", want: "[[unverified:span:t1/to-[EMAIL_1]-x]]"},
		{name: "a JSON array", text: "[[1, 2], [3]] and a[[i]]", want: "[[1, 2], [3]] and a[[i]]"},
		{name: "a citation after an open bracket", text: "[[[trace:t1]]", want: "[[[trace:t1]]", cited: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := testLedger().check(tc.text, true)
			assert.Equal(t, tc.want, got.text)
			assert.Empty(t, got.rest)
			assert.Len(t, got.cited, tc.cited)
			assert.Equal(t, tc.bad, got.bad)
		})
	}
}

// A text gives the same result wherever the stream splits it, and no piece ends inside a
// citation.
func TestCheckCitationsAcrossDeltas(t *testing.T) {
	t.Parallel()
	const text = "It failed [[span:t1/s1]] twice [[trace:t9]], see a[0][[trace:t1]] [x] [[span:t1/s1]] [[span:t1/[EMAIL_1]]] [[span:t1/task[RETRY_2]]]."
	whole := testLedger().check(text, true)
	assert.Equal(t, int64(1), whole.bad)
	assert.Len(t, whole.cited, 3)
	for size := 1; size < len(text); size++ {
		l := testLedger()
		var out strings.Builder
		var bad int64
		cited, rest := 0, ""
		for start := 0; start < len(text); start += size {
			end := min(start+size, len(text))
			got := l.check(rest+text[start:end], end == len(text))
			assert.Equal(t, strings.Count(got.text, "[["), strings.Count(got.text, "]]"), "size %d: %q", size, got.text)
			out.WriteString(got.text)
			rest = got.rest
			bad += got.bad
			cited += len(got.cited)
		}
		assert.Equal(t, whole.text, out.String(), "size %d", size)
		assert.Equal(t, whole.bad, bad)
		assert.Equal(t, len(whole.cited), cited)
	}
}

// Text that only looks like the start of a citation is not held back for ever.
func TestCheckHoldsBackABoundedText(t *testing.T) {
	t.Parallel()
	l := testLedger()
	assert.Equal(t, "[[trace:", l.check("[[trace:", false).rest)
	assert.Empty(t, l.check("[["+strings.Repeat("x", maxCitation+1), false).rest)
	assert.Empty(t, l.check("[[not a citation\n", false).rest)
}
