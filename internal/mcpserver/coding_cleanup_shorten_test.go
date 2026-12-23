package mcpserver

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/continua-ai/continua/internal/coding/answers"
)

// A long answer keeps each name with its reason, and says how many are left out.
func TestCleanupDone_Long(t *testing.T) {
	const why = "The file has other text there now, so Continua changed nothing."
	results := make([]answers.SetupResult, 20)
	for i := range results {
		results[i] = answers.SetupResult{Name: fmt.Sprintf("rule %d", i), Problem: why + " These are its lines:\n" + strings.Repeat("x", 400)}
	}
	done := cleanupDone(answers.BringBack, results)
	assert.Contains(t, done.Next, "nothing changed")
	for i := range results {
		assert.Contains(t, done.Failed[len(results)-1-i].Problem, "xxx")
		assert.True(t, done.shorten())
	}
	assert.Len(t, done.Failed, 20)
	assert.Zero(t, done.LeftOut)
	assert.Equal(t, why+" Continua still has its lines.", done.Failed[0].Problem)
	assert.True(t, done.shorten())
	assert.Equal(t, 1, done.LeftOut)
	assert.Len(t, done.Failed, 19)
	assert.False(t, (&cleanupResult{}).shorten())
}

// An answer that has to be short says that it does not name all of them.
func TestChangesAnswer_ShortenParts(t *testing.T) {
	a := &changesAnswer{Changes: []setupEffect{{Title: "3 things changed", Parts: []string{"a", "b", "c"}, Numbers: []string{"1"}}}}
	for range 3 {
		assert.True(t, a.shorten())
	}
	assert.Equal(t, setupEffect{Title: "3 things changed", Parts: []string{"a"}, PartsLeftOut: 2, Numbers: []string{}}, a.Changes[0])
}
