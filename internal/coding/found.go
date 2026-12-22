package coding

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
)

const (
	// maxFoundAge bounds how old the findings can be: time changes them too, and so can another
	// process that has the file open.
	maxFoundAge = time.Minute
	// searchPause is the least time between the starts of two searches that nobody waits for. After
	// one that took long it is searchShare times as long, so that an open page next to a busy agent
	// does not keep the computer busy.
	searchPause = 15 * time.Second
	searchShare = 10
)

// foundCache keeps the findings, because a page asks for them again and again and finding them
// reads every command.
type foundCache struct {
	// finding is held while one caller finds them, and the others wait for its result.
	finding sync.Mutex
	// deciding is held while a decision goes into the file and then into found, so that two of
	// them come into both in the same order.
	deciding sync.Mutex

	// mu guards the fields below. A write never waits for a search.
	mu sync.Mutex
	// writes counts what was written, and changes the part of it after which nobody may see what was
	// found before: text can be gone.
	writes, changes int
	// at is when the search began that found this, or zero, and foundAt has writes of that time.
	at       time.Time
	foundAt  int
	took     time.Duration
	settings Settings
	found    foundAll
	// known has what an answer needs of each finding and habit of the last search. A write does
	// not empty it, so that an answer never waits for a search. It has no text.
	known map[string]known
	// searching is true while a search runs that nobody waits for.
	searching bool
}

// known is under which id finding_answers has a finding or a habit, and its kind.
type known struct{ answeredAs, kind string }

// searchStart says when a search began.
type searchStart struct {
	at              time.Time
	writes, changes int
	settings        Settings
}

func (c *foundCache) begin(settings Settings) searchStart {
	c.mu.Lock()
	defer c.mu.Unlock()
	return searchStart{time.Now(), c.writes, c.changes, settings}
}

// written returns how many writes there were.
func (c *foundCache) written() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writes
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
// Another process can have changed the settings, and then hidden text must not come back.
func (c *foundCache) get(settings Settings) (found foundAll, isNew, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.found, c.isNew() && c.settings == settings, !c.at.IsZero() && c.settings == settings
}

func (c *foundCache) isNew() bool { return c.foundAt == c.writes && time.Since(c.at) < maxFoundAge }

// put keeps what a search found, unless something changed since it began.
func (c *foundCache) put(found foundAll, began searchStart) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.known = found.known()
	if c.changes == began.changes {
		c.at, c.foundAt, c.took = began.at, began.writes, time.Since(began.at)
		c.settings, c.found = began.settings, found
	}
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

// startLater reports whether a search that nobody waits for may start now, and notes that it did.
func (c *foundCache) startLater() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.searching || !c.at.IsZero() && (c.isNew() || time.Since(c.at) < max(searchPause, searchShare*c.took)) {
		return false
	}
	c.searching = true
	return true
}

func (c *foundCache) endLater() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.searching = false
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

// Quick returns the same open file for a caller that must not wait. What it says about findings and
// habits can be from before the last things that the agents did: then IsOutdated is true, and a
// search goes on in the background, so the caller can ask again. Only the first search, and the one
// after the user deleted or hid something, makes it wait.
func (db *DB) Quick() *DB {
	if db.background == nil { // A file that is open for one answer has nothing from before.
		return db
	}
	quick := *db
	quick.quick = true
	return &quick
}

// IsOutdated reports whether what Quick says now is from before the last write. When nothing is kept,
// it waits for a search, and that is of now.
func (db *DB) IsOutdated() bool {
	db.found.mu.Lock()
	defer db.found.mu.Unlock()
	return !db.found.at.IsZero() && !db.found.isNew()
}

// SearchLater searches in the background, unless it did a short time ago or nothing is new.
func (db *DB) SearchLater() {
	if db.background == nil || !db.found.startLater() {
		return
	}
	db.background.runs.Go(func() {
		defer db.found.endLater()
		waiting := *db
		waiting.quick = false
		if _, err := waiting.findAll(db.background.ctx); err != nil && db.background.ctx.Err() == nil {
			slog.Warn("coding_search_failed", "err", err)
		}
	})
}

// findAll returns the findings and the habits. The caller must not change them.
func (db *DB) findAll(ctx context.Context) (foundAll, error) {
	if found, ok, err := db.kept(ctx); ok || err != nil {
		return found, err
	}
	db.found.finding.Lock()
	defer db.found.finding.Unlock()
	// Another caller can have found them meanwhile.
	if found, ok, err := db.kept(ctx); ok || err != nil {
		return found, err
	}
	settings, err := db.Settings(ctx)
	if err != nil {
		return foundAll{}, err
	}
	began, searcher := db.found.begin(settings), *db
	if db.search != nil {
		searcher.q = codingsqlite.New(db.search)
	}
	found, err := searcher.find(ctx, settings)
	if err != nil {
		return foundAll{}, err
	}
	db.found.put(found, began)
	return found, nil
}

// kept returns what the last search found, when the caller can take it.
func (db *DB) kept(ctx context.Context) (found foundAll, ok bool, err error) {
	settings, err := db.Settings(ctx)
	if err != nil {
		return foundAll{}, false, err
	}
	found, isNew, ok := db.found.get(settings)
	if ok && !isNew && db.quick {
		db.SearchLater()
	}
	return found, ok && (isNew || db.quick), nil
}
