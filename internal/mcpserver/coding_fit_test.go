package mcpserver

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/coding/answers"
)

// odd has characters that need six bytes in JSON.
func odd(size int) string { return strings.Repeat("\x01", size) }

func fitted(t *testing.T, result answer, limit int) string {
	t.Helper()
	text, err := fit(result, limit)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(text), limit)
	assert.True(t, json.Valid(text))
	return string(text)
}

func TestFit_CommandWithOddCharacters(t *testing.T) {
	for _, letter := range []string{"\x01", "语", "🦭", "a"} {
		long := strings.Repeat(letter, 320)
		one := claim{ID: "claim_1", Kind: "failing_command", Says: long, Next: long, LastError: long, Proof: []string{"step_1-1", "step_1-2", "step_1-3"}}
		result := &commandAnswer{Known: true, Says: "It ran 4 times.", Next: "Ask the user.", Claims: []claim{one, one}, LastError: long, LastFailed: "step_1-1", Trust: trust,
			Refused: &refusedBefore{Command: long, Times: 4, Last: "2026-12-22", Proof: "step_1-9"}}
		text := fitted(t, result, 1536)
		assert.Contains(t, text, "claim_1")
		assert.Contains(t, text, "Ask the user.")
		assert.Contains(t, text, "step_1-9")
		assert.True(t, result.More)
	}
}

// Each case of this project is on one page, also when other ones are between them and when the
// texts are much longer than a page.
func TestFit_CasesPageByPage(t *testing.T) {
	const total = 39
	elsewhere := func(i int) bool { return i%4 == 1 }
	var seen []string
	offset, hidden := 0, 0
	for pages := 0; ; pages++ {
		require.Less(t, pages, total)
		result := &claimAnswer{Claim: claim{ID: "claim_1", Says: odd(200), Next: odd(200)}, Total: total, offset: offset}
		shown := min(casesPerPage, total-offset)
		for i := offset; i < offset+shown; i++ {
			if elsewhere(i) {
				result.Elsewhere++
				continue
			}
			result.Cases = append(result.Cases, caseSeen{place: i, ID: fmt.Sprintf("step_%d", i), Session: odd(80), Command: odd(300), Evidence: odd(200)})
		}
		result.page(offset, shown, total)
		fitted(t, result, 6144)
		for _, c := range result.Cases {
			seen = append(seen, c.ID)
		}
		hidden += result.Elsewhere
		if result.NextOffset == nil {
			break
		}
		require.Greater(t, *result.NextOffset, offset)
		offset = *result.NextOffset
	}
	var want []string
	for i := range total {
		if !elsewhere(i) {
			want = append(want, fmt.Sprintf("step_%d", i))
		}
	}
	assert.Equal(t, want, seen)
	assert.Equal(t, total, len(seen)+hidden)
}

// An agent gets one suggestion for all that one change answers, with the names of the others.
func TestFit_SameChange(t *testing.T) {
	unused := answers.Claim{ID: "claim_1", Extension: &answers.Extension{Kind: agentlog.Skill, Name: "a"}}
	for range 60 {
		unused.SameChange = append(unused.SameChange, answers.Claim{Extension: &answers.Extension{Kind: agentlog.MCPServer, Name: "x"}})
	}
	mapped := (&question{}).claim(&unused)
	assert.Equal(t, 60, mapped.SameChangeTotal)
	assert.Len(t, mapped.SameChange, maxSameChange)

	for i := range mapped.SameChange {
		mapped.SameChange[i] = sameChange{"claim_0123456789abcdef", odd(20)}
	}
	result := &suggestionsAnswer{Suggestions: []claim{mapped, mapped, mapped, mapped, mapped}, Total: 5}
	fitted(t, result, 6144)
	assert.Len(t, result.Suggestions, 5, "names go first")
	assert.Zero(t, result.NextOffset)
}
