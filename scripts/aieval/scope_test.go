package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The eval sends a question about the project as the UI does: the test of aiScope.ts
// holds the text, so the two cannot drift apart.
func TestWithProjectScopeMatchesTheUI(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("../../web/src/components/ai/aiScope.test.ts")
	require.NoError(t, err)
	now := regexp.MustCompile(`const NOW = new Date\('([^']+)'\)`).FindSubmatch(data)
	want := regexp.MustCompile(`withScope\('What failed today\?', \{\}, NOW\)\)\.toBe\(\s*'([^']+)'`).FindSubmatch(data)
	zone := regexp.MustCompile(`vi\.stubEnv\('TZ', '([^']+)'\)`).FindSubmatch(data)
	require.NotNil(t, now, "NOW of aiScope.test.ts")
	require.NotNil(t, want, "the first withScope case of aiScope.test.ts")
	require.NotNil(t, zone, "the zone of aiScope.test.ts")

	at, err := time.Parse(time.RFC3339, string(now[1]))
	require.NoError(t, err)
	loc, err := time.LoadLocation(string(zone[1]))
	require.NoError(t, err)
	assert.Equal(t, strings.ReplaceAll(string(want[1]), `\n`, "\n"), withProjectScope("What failed today?", at.In(loc)))
}
