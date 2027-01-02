package journal

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/aryanvijaywargia/continua/db/gen/go/enginesqlite"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// maxGroup is the largest number of writes in one transaction. It bounds how long a
// group holds the write connection that ingest shares.
const maxGroup = 128

// errAborted is the outcome of a write that a panic or runtime.Goexit ended, and of the
// other writes in the transaction of a Goexit.
var errAborted = errors.New("journal: the transaction was aborted")

// write is one WithTx that waits for its outcome.
type write struct {
	ctx context.Context
	fn  func(context.Context, *Tx) error
	// err is the outcome, and panicked the value and the stack of a panic of fn. Both are
	// set before done closes.
	err      error
	panicked string
	done     chan struct{}
}

// wait returns the outcome. A panic of fn goes on here, in the goroutine of its caller:
// the goroutine that ran fn has nothing to do with it.
func (w *write) wait() error {
	<-w.done
	if w.panicked != "" {
		panic(w.panicked)
	}
	return w.err
}

func (w *write) run(ctx context.Context, tx *Tx) {
	defer func() {
		if v := recover(); v != nil {
			w.err = errAborted
			w.panicked = fmt.Sprintf("%v\n\n%s", v, debug.Stack())
		}
	}()
	w.err = w.fn(ctx, tx)
}

// writeQueue holds the writes that no transaction has taken yet, oldest first.
type writeQueue struct {
	mu      sync.Mutex
	waiting []*write
}

func (q *writeQueue) add(w *write) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.waiting = append(q.waiting, w)
}

// take removes the oldest n writes, or fewer when fewer wait, and returns them.
func (q *writeQueue) take(n int) []*write {
	q.mu.Lock()
	defer q.mu.Unlock()
	n = min(n, len(q.waiting))
	taken := slices.Clone(q.waiting[:n])
	q.waiting = slices.Delete(q.waiting, 0, n)
	return taken
}

// remove takes w back, and returns false when a transaction has taken it.
func (q *writeQueue) remove(w *write) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	i := slices.Index(q.waiting, w)
	if i < 0 {
		return false
	}
	q.waiting = slices.Delete(q.waiting, i, i+1)
	return true
}

// commit queues fn and returns its outcome once the transaction that ran it has ended.
func (s *Store) commit(ctx context.Context, fn func(context.Context, *Tx) error) error {
	w := &write{ctx: ctx, fn: fn, done: make(chan struct{})}
	s.writes.add(w)
	for {
		select {
		case <-w.done:
			return w.wait()
		case s.leading <- struct{}{}:
			// The last group ended before this caller could lead. When w was in it, nothing is
			// left to lead for.
			select {
			case <-w.done:
				<-s.leading
				return w.wait()
			default:
			}
			s.commitGroup(ctx)
		case <-ctx.Done():
			if s.writes.remove(w) {
				return fmt.Errorf("wait for the journal's transaction: %w", ctx.Err())
			}
			// Its transaction runs, so whether the write happened is known soon.
			return w.wait()
		}
	}
}

// commitGroup runs waiting writes in one transaction. It takes them only once the
// transaction has begun, so every write that arrived while the caller waited for the
// write connection is in it, and it goes on with those that arrive while it runs. ctx,
// the context of the write that leads, bounds that wait only.
func (s *Store) commitGroup(ctx context.Context) {
	defer func() { <-s.leading }()
	var group []*write
	err := errAborted
	// Also runs when a body calls runtime.Goexit, as a failed test does: the other callers
	// must not wait forever.
	defer func() {
		for _, w := range group {
			if w.err == nil {
				w.err = err
			}
			close(w.done)
		}
	}()
	err = s.db.WithEngineTx(ctx, func(sqlTx *sql.Tx, platform store.Tx) error {
		for len(group) < maxGroup {
			next := s.writes.take(1)
			if len(next) == 0 {
				break
			}
			group = append(group, next...)
			if err := s.runWrite(sqlTx, platform, next[0]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil && len(group) == 0 && ctx.Err() == nil {
		// The transaction did not begin. Each write that waits would fail the same way, and
		// after the same wait, one after the other.
		group = s.writes.take(maxGroup)
	}
}

// runWrite runs w in a savepoint, so an error of its body undoes its own writes only. It
// fails when the whole transaction is lost: some errors of SQLite, such as a full disk,
// roll it back, and then the savepoint is gone.
func (s *Store) runWrite(sqlTx *sql.Tx, platform store.Tx, w *write) error {
	if err := w.ctx.Err(); err != nil {
		w.err = err
		return nil
	}
	ctx := context.WithoutCancel(w.ctx)
	if _, err := sqlTx.ExecContext(ctx, "SAVEPOINT journal_write"); err != nil {
		return fmt.Errorf("open a savepoint: %w", err)
	}
	// Microseconds, as the columns store it, so a row reads back as it was written.
	now := time.UnixMicro(time.Now().UnixMicro()).UTC()
	end := "RELEASE journal_write"
	w.run(ctx, &Tx{reader: reader{q: s.writeQ.Load().WithTx(sqlTx)}, Platform: platform, now: now})
	if w.err != nil {
		end = "ROLLBACK TO journal_write; RELEASE journal_write"
	}
	if _, err := sqlTx.ExecContext(ctx, end); err != nil {
		return fmt.Errorf("close a savepoint: %w", errors.Join(err, w.err))
	}
	return nil
}

// prepare prepares the queries on the write connection, once. No transaction of this
// goroutine may be open: it would hold the only write connection.
func (s *Store) prepare(ctx context.Context) error {
	s.prepareMu.Lock()
	defer s.prepareMu.Unlock()
	if s.writeQ.Load() != nil {
		return nil
	}
	q, err := enginesqlite.Prepare(ctx, s.db.WriteDB())
	if err != nil {
		return fmt.Errorf("prepare the journal's queries: %w", err)
	}
	// The statements close with the write connection.
	s.writeQ.Store(q)
	return nil
}
