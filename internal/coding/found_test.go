package coding

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentlog"
)

// A page gets what the last search found while an agent works, and the new search goes on behind it.
func TestQuick_ShowsTheLastSearch(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	storeAll(t, db, day(9, "a").sh("go test ./... | tail", failOutput, agentlog.OK),
		day(8, "b").sh("go test ./... | tail", failOutput, agentlog.OK).sh("ls", "", agentlog.OK))
	page := db.Quick()
	assert.Empty(t, findingsOf(t, page, FindingUnmarked), "the first search is waited for")
	assert.False(t, page.IsOutdated())

	store(t, db, mainFile("third"), &day(7, "c").sh("go test ./... | tail", failOutput, agentlog.OK).Batch)
	assert.True(t, page.IsOutdated())
	assert.Empty(t, findingsOf(t, page, FindingUnmarked), "from before the third session")
	assert.False(t, db.found.startLater(), "the last search was a moment ago")

	db.found.mu.Lock()
	db.found.at = db.found.at.Add(-searchPause)
	db.found.mu.Unlock()
	assert.Empty(t, findingsOf(t, page, FindingUnmarked))
	require.Eventually(t, func() bool { return !page.IsOutdated() }, 10*time.Second, 5*time.Millisecond)
	assert.Len(t, findingsOf(t, page, FindingUnmarked), 1)

	// What the user hides or deletes is gone at once.
	require.NoError(t, db.DeleteSession(ctx, "s0"))
	assert.Empty(t, findingsOf(t, page, FindingUnmarked))
	assert.False(t, page.IsOutdated())
}

// Someone who asks for the answer of now waits for it, also while an older one is kept.
func TestFindings_AreOfNow(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, day(9, "a").sh("go test ./... | tail", failOutput, agentlog.OK), day(8, "b").sh("go test ./... | tail", failOutput, agentlog.OK))
	assert.Empty(t, findingsOf(t, db.Quick(), FindingUnmarked))
	store(t, db, mainFile("third"), &day(7, "c").sh("go test ./... | tail", failOutput, agentlog.OK).Batch)
	assert.Len(t, findingsOf(t, db, FindingUnmarked), 1)
	assert.Len(t, findingsOf(t, db.Quick(), FindingUnmarked), 1)
}

// A search that takes longer than the time between two things that the agents do is kept all the same,
// and one that began before the user deleted something is not.
func TestFoundCache_KeepsALongSearch(t *testing.T) {
	var cache foundCache
	found := foundAll{findings: []Finding{{ID: "a"}}}
	began := cache.begin(Settings{})
	cache.outdate()
	cache.put(found, began)
	kept, isNew, ok := cache.get(Settings{})
	assert.True(t, ok)
	assert.False(t, isNew)
	assert.Equal(t, found, kept)

	began = cache.begin(Settings{})
	cache.drop()
	cache.put(found, began)
	kept, _, ok = cache.get(Settings{})
	assert.False(t, ok)
	assert.Empty(t, kept.findings)
}

// The list of all sessions is read once for a page, and what a caller does with it stays with the caller.
func TestAllSessions_AreKept(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	storeAll(t, db, day(9, "a"), day(8, "b"))
	first, err := db.allSessions(ctx)
	require.NoError(t, err)
	at := db.sessions.at
	first[0].Title = "changed"
	second, err := db.allSessions(ctx)
	require.NoError(t, err)
	if db.sessions.at.Equal(at) { // Else the computer was very slow.
		assert.Same(t, first[1].row, second[1].row)
	}
	assert.NotEqual(t, "changed", second[0].Title)

	store(t, db, mainFile("third"), &day(7, "c").Batch)
	third, err := db.allSessions(ctx)
	require.NoError(t, err)
	assert.Len(t, third, 3)
}
