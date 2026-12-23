package coding

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
)

const (
	// maxFoundAge bounds how old the findings can be: time changes them too, and so can another
	// process that has the file open.
	maxFoundAge = 3 * time.Minute
	// searchPause is the least time between the starts of two searches that nobody waits for. After
	// one that took long it is searchShare times as long, so that an open page next to a busy agent
	// does not keep the computer busy.
	searchPause = 15 * time.Second
	searchShare = 10
	// longestPause is what the pause grows to, twice as long each time, while the searches find the
	// same: an agent at work writes all the time, and seldom something that a page would show.
	longestPause = 5 * time.Minute
)

// foundCache keeps the findings, because a page asks for them again and again and finding them
// reads every command.
type foundCache struct {
	// deciding is held while a decision goes into the file and then into found, so that two of
	// them come into both in the same order.
	deciding sync.Mutex

	// mu guards the fields below. A write never waits for a search.
	mu sync.Mutex
	// writes counts what was written, and changes the part of it after which nobody may see what was
	// found before: text can be gone.
	writes, changes int
	// at is when the search began that found this, or zero, and foundAt has writes of that time.
	at      time.Time
	foundAt int
	took    time.Duration
	// same counts the searches in a row that found the same as the one before.
	same int
	// news counts the searches that a page wants to hear of: they found something else, or looked at
	// what an agent did since the one before.
	news  int
	text  textState
	found foundAll
	// known has what an answer needs of each finding and habit of the last search. A write does
	// not empty it, so that an answer never waits for a search. It has no text.
	known map[string]known
	// running is the search that runs now, or nil. All who need one share it, and it goes on when the
	// one who asked for it left. searches counts them, and tried is when the last one began.
	running  *searchRun
	searches int
	tried    time.Time
	// failed is why the last search found nothing, or nil.
	failed error
}

// searchRun is one search. found and err are there when done is closed.
type searchRun struct {
	number int
	done   chan struct{}
	found  foundAll
	err    error
}

// textState is what decides which text may still show. Another process can change it.
type textState struct {
	settings Settings
	// removals counts how often stored text was removed.
	removals int64
}

// known is under which id finding_answers has a finding or a habit, and its kind.
type known struct {
	answeredAs storedAs
	kind       string
}

// searchStart says when a search began.
type searchStart struct {
	at              time.Time
	writes, changes int
	text            textState
}

func (c *foundCache) begin(now textState) searchStart {
	c.mu.Lock()
	defer c.mu.Unlock()
	return searchStart{time.Now(), c.writes, c.changes, now}
}

// written returns how many writes there were.
func (c *foundCache) written() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writes
}

// revision changes with each write and with each search that a page wants to hear of.
func (c *foundCache) revision() (writes, news int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writes, c.news
}

// drop forgets what was found, also for those who take what is older.
func (c *foundCache) drop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes++
	c.changes++
	c.at, c.found = time.Time{}, foundAll{}
}

// outdate notes that an agent did something new.
func (c *foundCache) outdate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes++
}

// forget makes the next answer look again whether its finding is still there.
func (c *foundCache) forget() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.known = nil
}

// get returns what was found, and whether it is of now. It is not ok when there is nothing to show.
// Another process can have hidden or removed text, and then that must not come back.
func (c *foundCache) get(now textState) (found foundAll, isNew, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ok = !c.at.IsZero() && c.text == now
	return c.found, ok && c.isNew(), ok
}

func (c *foundCache) isNew() bool { return c.foundAt == c.writes && time.Since(c.at) < maxFoundAge }

// put keeps what a search found, unless something changed since it began.
func (c *foundCache) put(found foundAll, began searchStart) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.changes != began.changes {
		c.known, c.same = nil, 0 // It can have what is gone now, and what was known before lacks what is new.
		return
	}
	before := c.known
	c.known = found.known()
	if before != nil && maps.Equal(before, c.known) {
		c.same++
	} else {
		c.same = 0
	}
	if c.same == 0 || c.foundAt < began.writes {
		c.news++
	}
	c.at, c.foundAt, c.took = began.at, began.writes, time.Since(began.at)
	c.text, c.found = began.text, found
}

// change is drop for what the user said about findings, which changes no other number of what was
// found. So with gets it into what is kept, or says that it can't, and nobody has to search again.
func (c *foundCache) change(with func(foundAll) (found foundAll, ok bool)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	wasNew := c.foundAt == c.writes
	c.writes++
	c.changes++ // A search that runs now can have read the answers before this one.
	if wasNew {
		c.foundAt = c.writes
	}
	found, ok := with(c.found)
	if !ok {
		c.at = time.Time{}
	}
	c.found = found
}

// mayStart reports whether a search that nobody waits for may start now.
func (c *foundCache) mayStart() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.running != nil || !c.at.IsZero() && c.isNew():
		return false
	case c.at.IsZero() && c.failed == nil:
		return true
	default:
		return time.Since(c.tried) >= c.pause()
	}
}

func (c *foundCache) pause() time.Duration {
	pause := max(searchPause, searchShare*c.took)
	if c.failed != nil {
		return pause // The page shows an error until one succeeds.
	}
	for i := 0; i < c.same && pause < longestPause; i++ {
		pause = min(2*pause, longestPause)
	}
	return pause
}

// join returns the search that runs now, or a new one, which the caller has to do.
func (c *foundCache) join() (run *searchRun, isNew bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.running != nil {
		return c.running, false
	}
	c.searches++
	c.tried = time.Now()
	c.running = &searchRun{number: c.searches, done: make(chan struct{})}
	return c.running, true
}

func (c *foundCache) end(run *searchRun, failed error) {
	c.mu.Lock()
	c.running, c.failed = nil, failed
	c.mu.Unlock()
	close(run.done)
}

func (c *foundCache) state() (searches int, failed error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.searches, c.failed
}

// background runs what goes on after the call that started it.
type background struct {
	ctx  context.Context //nolint:containedctx // It ends with the file, and not with a call.
	stop context.CancelFunc
	runs sync.WaitGroup
}

func newBackground() *background {
	b := &background{}
	b.ctx, b.stop = context.WithCancel(context.Background())
	return b
}

func (b *background) close() {
	b.stop()
	b.runs.Wait()
}

// stopSearching ends the search that runs, because what comes next needs the file for itself. No
// other call may run meanwhile.
func (db *DB) stopSearching() {
	db.background.close()
	db.background.ctx, db.background.stop = context.WithCancel(context.Background())
}

// Quick returns the same open file for a caller that must not wait. What it says about findings and
// habits can be from before the last things that the agents did: then IsOutdated is true, and a
// search goes on in the background, so the caller can ask again. Only the first search, and the one
// after the user deleted or hid something, makes it wait.
func (db *DB) Quick() *DB {
	quick := *db
	quick.quick = true
	return &quick
}

// IsOutdated reports whether what Quick says now is from before the last write. Then a search starts,
// unless the last one was a short time ago. When nothing is kept, Quick waits for what is of now.
func (db *DB) IsOutdated() bool {
	db.found.mu.Lock()
	outdated := !db.found.at.IsZero() && !db.found.isNew()
	db.found.mu.Unlock()
	if outdated {
		db.SearchLater()
	}
	return outdated
}

// SearchLater searches in the background, unless it did a short time ago or nothing is new.
func (db *DB) SearchLater() {
	if db.found.mayStart() {
		db.search()
	}
}

// search returns the search that runs now, and starts one when none does.
func (db *DB) search() *searchRun {
	run, isNew := db.found.join()
	if !isNew {
		return run
	}
	db.background.runs.Go(func() {
		ctx := db.background.ctx
		run.found, run.err = db.searchSafely(ctx)
		failed := run.err
		if ctx.Err() != nil {
			failed = nil
		}
		if failed != nil {
			slog.Warn("coding_search_failed", "err", failed)
		}
		db.found.end(run, failed)
	})
	return run
}

// searchSafely searches for any stored content: a command that a rule cannot handle must not stop the
// server.
func (db *DB) searchSafely(ctx context.Context) (found foundAll, err error) {
	defer func() {
		if cause := recover(); cause != nil {
			err = panicked("the search", cause)
		}
	}()
	now, err := db.textState(ctx)
	if err != nil {
		return foundAll{}, err
	}
	began, searcher := db.found.begin(now), *db
	if db.searchDB != nil {
		searcher.q = codingsqlite.New(db.searchDB)
	}
	if found, err = searcher.find(ctx, now.settings); err != nil {
		return foundAll{}, err
	}
	db.found.put(found, began)
	return found, nil
}

// findAll returns the findings and the habits. The caller must not change them.
func (db *DB) findAll(ctx context.Context) (foundAll, error) {
	before, _ := db.found.state()
	for {
		if found, ok, err := db.kept(ctx); ok || err != nil {
			return found, err
		}
		run := db.search()
		select {
		case <-run.done:
		case <-ctx.Done():
			return foundAll{}, ctx.Err()
		}
		if run.number > before { // Else it can have missed what was written before this call.
			return run.found, run.err
		}
	}
}

// kept returns what the last search found, when the caller can take it.
func (db *DB) kept(ctx context.Context) (found foundAll, ok bool, err error) {
	now, err := db.textState(ctx)
	if err != nil {
		return foundAll{}, false, err
	}
	found, isNew, ok := db.found.get(now)
	if ok && !isNew && db.quick {
		db.SearchLater()
		if _, failed := db.found.state(); failed != nil {
			return foundAll{}, false, failed // Else nobody sees that the list does not change any more.
		}
	}
	return found, ok && (isNew || db.quick), nil
}

func (db *DB) textState(ctx context.Context) (textState, error) {
	row, err := db.q.GetSettings(ctx)
	if err != nil {
		return textState{}, fmt.Errorf("read the settings: %w", err)
	}
	return textState{settings: settingsOf(&row), removals: row.Removals}, nil
}
