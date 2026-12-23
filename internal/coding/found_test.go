package coding

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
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
	assert.False(t, db.found.mayStart(), "the last search was a moment ago")

	db.found.wait()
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
	began := cache.begin(textState{})
	cache.outdate()
	cache.put(found, began)
	kept, isNew, ok := cache.get(textState{})
	assert.True(t, ok)
	assert.False(t, isNew)
	assert.Equal(t, found, kept)

	began = cache.begin(textState{})
	cache.drop()
	cache.put(found, began)
	kept, _, ok = cache.get(textState{})
	assert.False(t, ok)
	assert.Empty(t, kept.findings)
}

// An agent at work writes all the time. While that shows nothing new, the searches get fewer.
func TestFoundCache_SearchesLessWhileNothingIsNew(t *testing.T) {
	var cache foundCache
	search := func(ids ...string) time.Duration {
		began := cache.begin(textState{})
		var found foundAll
		for _, id := range ids {
			found.findings = append(found.findings, Finding{ID: id})
		}
		cache.put(found, began)
		return cache.pause()
	}
	assert.Equal(t, searchPause, search("a"))
	assert.Equal(t, 2*searchPause, search("a"))
	assert.Equal(t, 4*searchPause, search("a"))
	assert.Equal(t, 8*searchPause, search("a"))
	assert.Equal(t, 16*searchPause, search("a"))
	assert.Equal(t, longestPause, search("a"))
	assert.Equal(t, longestPause, search("a"))
	assert.Equal(t, searchPause, search("a", "b"))
	assert.Equal(t, 2*searchPause, search("a", "b"))

	cache.failed = assert.AnError
	assert.Equal(t, searchPause, cache.pause(), "the page shows an error until a search succeeds")
	cache.failed = nil

	began := cache.begin(textState{})
	cache.drop()
	cache.put(foundAll{}, began)
	assert.Equal(t, searchPause, cache.pause(), "the search was for nothing")

	cache.took = longestPause // A search that takes very long gets no shorter pause.
	assert.Equal(t, searchShare*longestPause, cache.pause())
}

// A page loads its numbers again after each new revision. So a search that found the same as before,
// and to which nobody added anything, makes none: it would lead to the next search, and so on.
func TestFoundCache_Revision(t *testing.T) {
	var cache foundCache
	changed := func(do func()) bool {
		writes, news := cache.revision()
		do()
		nowWrites, nowNews := cache.revision()
		return writes != nowWrites || news != nowNews
	}
	search := func(id string) func() {
		return func() { cache.put(foundAll{findings: []Finding{{ID: id}}}, cache.begin(textState{})) }
	}
	assert.True(t, changed(search("a")))
	assert.False(t, changed(search("a")))
	assert.True(t, changed(search("b")))
	assert.True(t, changed(cache.outdate))
	assert.True(t, changed(search("b")), "the page still says that it is outdated")
	assert.False(t, changed(search("b")))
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

// wait makes the last search one that was some time ago.
func (c *foundCache) wait() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at, c.tried = c.at.Add(-searchPause), c.tried.Add(-searchPause)
}

// Text that another process removed does not come back from what this one keeps.
func TestQuick_ForgetsWhatAnotherProcessRemoved(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	storeAll(t, db, day(9, "a").sh("go test ./... | tail", failOutput, agentlog.OK), day(8, "b").sh("go test ./... | tail", failOutput, agentlog.OK),
		day(7, "c").sh("go test ./... | tail", failOutput, agentlog.OK))
	page := db.Quick()
	assert.Len(t, findingsOf(t, page, FindingUnmarked), 1)

	other, err := Open(ctx, db.path)
	require.NoError(t, err)
	defer func() { require.NoError(t, other.Close()) }()
	require.NoError(t, other.DeleteSession(ctx, "s0"))
	assert.Empty(t, findingsOf(t, page, FindingUnmarked))
}

// All who need a search share one, also when the first of them leaves, and nobody gets an older one.
func TestSearch_IsShared(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, day(9, "a").sh("go test ./... | tail", failOutput, agentlog.OK), day(8, "b").sh("go test ./... | tail", failOutput, agentlog.OK))
	run, isNew := db.found.join() // A search that began before the third session, and still runs.
	require.True(t, isNew)
	left, leave := context.WithCancel(context.Background())
	leave()
	_, err := db.findAll(left)
	require.ErrorIs(t, err, context.Canceled)

	store(t, db, mainFile("third"), &day(7, "c").sh("go test ./... | tail", failOutput, agentlog.OK).Batch)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			found, err := db.findAll(context.Background())
			assert.NoError(t, err)
			assert.Len(t, found.findings, 1)
		})
	}
	time.Sleep(20 * time.Millisecond) // They wait for the old search.
	db.found.end(run, nil)
	wg.Wait()
	searches, _ := db.found.state()
	assert.Equal(t, 2, searches)
}

// A search that fails says so instead of showing the same list for ever, and is not tried again at once.
func TestQuick_SaysThatTheSearchFails(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, day(9, "a").sh("go test ./... | tail", failOutput, agentlog.OK))
	page, ctx := db.Quick(), context.Background()
	assert.Empty(t, findingsOf(t, page, FindingUnmarked))
	db.found.outdate()
	db.found.wait()
	run, _ := db.found.join()
	db.found.end(run, assert.AnError)
	_, err := page.findAll(ctx)
	require.ErrorIs(t, err, assert.AnError)
	searches, _ := db.found.state()
	assert.Equal(t, 2, searches)

	db.found.wait()
	require.True(t, page.IsOutdated())
	require.Eventually(t, func() bool { return !page.IsOutdated() }, 10*time.Second, 5*time.Millisecond)
	_, err = page.findAll(ctx)
	require.NoError(t, err)
}

// A file that is stored from its start again gives its steps the ids of others.
func TestQuick_ForgetsAFileThatWasRewritten(t *testing.T) {
	db := openTestDB(t)
	storeAll(t, db, day(9, "a").sh("go test ./... | tail", failOutput, agentlog.OK))
	assert.Empty(t, findingsOf(t, db, FindingUnmarked))
	again := day(9, "a").sh("ls", "", agentlog.OK)
	require.NoError(t, db.Import(context.Background(), mainFile("s0"), func(u *Update) error {
		if err := u.Reset(); err != nil {
			return err
		}
		return u.Apply(&again.Batch, 0, &Position{Offset: 1, Size: 1, ReaderVersion: 1})
	}))
	now, err := db.textState(context.Background())
	require.NoError(t, err)
	_, _, ok := db.found.get(now)
	assert.False(t, ok)
}

// The search of this process does not stop the user from removing something.
func TestService_StopsTheSearchForADecision(t *testing.T) {
	s := NewService(filepath.Join(t.TempDir(), "coding.db"))
	require.NoError(t, s.Consent(context.Background(), []agentlog.Agent{agentlog.ClaudeCode}, SettingsChange{}))
	defer func() { require.NoError(t, s.Close()) }()
	ended := make(chan struct{})
	ctx := s.db.background.ctx
	s.db.background.runs.Go(func() { <-ctx.Done(); close(ended) })
	require.NoError(t, s.ChangeSettings(context.Background(), SettingsChange{}))
	<-ended
	require.NoError(t, s.db.background.ctx.Err())
}

// Text that got too old goes from what is kept too.
func TestQuick_ForgetsTextThatIsTooOld(t *testing.T) {
	db, ctx := openTestDB(t), context.Background()
	storeAll(t, db, day(9, "a").sh("go test ./... | tail", failOutput, agentlog.OK), day(8, "b").sh("go test ./... | tail", failOutput, agentlog.OK),
		day(7, "c").sh("go test ./... | tail", failOutput, agentlog.OK))
	assert.Len(t, findingsOf(t, db, FindingUnmarked), 1)
	require.NoError(t, db.ExpireText(ctx))
	now, err := db.textState(ctx)
	require.NoError(t, err)
	_, _, ok := db.found.get(now)
	assert.True(t, ok, "nothing was too old")

	require.NoError(t, db.add(ctx, func(q *codingsqlite.Queries) error { return q.NoteRemoval(ctx) }))
	now, err = db.textState(ctx)
	require.NoError(t, err)
	_, _, ok = db.found.get(now)
	assert.False(t, ok)
}
