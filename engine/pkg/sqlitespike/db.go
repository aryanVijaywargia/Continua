// Package sqlitespike is the throwaway SQLite port of the engine's minimum path
// for the go/no-go spike in #447. It reuses the production replay core
// (engine/internal/workflow) unchanged and replaces only the store and the
// commit side. It is not production code.
package sqlitespike

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

//go:embed schema.sql
var engineSchema string

// Stats counts what the go/no-go criteria need: SQLITE_BUSY results and the
// write lock wait and hold times of every write transaction in this process.
type Stats struct {
	Busy     atomic.Int64
	WriteTxs atomic.Int64

	mu    sync.Mutex
	waits []time.Duration
	holds []time.Duration
}

func (s *Stats) record(wait, hold time.Duration) {
	s.mu.Lock()
	s.waits = append(s.waits, wait)
	s.holds = append(s.holds, hold)
	s.mu.Unlock()
}

// Summary returns p50, p99 and max of the write lock wait and hold times.
func (s *Stats) Summary() (waitP50, waitP99, waitMax, holdP50, holdP99, holdMax time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	waitP50, waitP99, waitMax = Percentiles(s.waits)
	holdP50, holdP99, holdMax = Percentiles(s.holds)
	return
}

// Percentiles returns p50, p99 and max of samples.
func Percentiles(samples []time.Duration) (p50, p99, maxV time.Duration) {
	if len(samples) == 0 {
		return 0, 0, 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	at := func(q float64) time.Duration { return sorted[int(q*float64(len(sorted)-1))] }
	return at(0.50), at(0.99), sorted[len(sorted)-1]
}

// DB is one process's handle on the shared file: one write connection (every
// write transaction is BEGIN IMMEDIATE) and a small read pool.
type DB struct {
	Path  string
	W     *sql.DB
	R     *sql.DB
	Stats *Stats
}

// Open opens path in WAL mode with busy_timeout=5000. synchronous is FULL for
// engine history writes and NORMAL for ingest (the plan, section 6 item 5).
func Open(path, synchronous string) (*DB, error) {
	w, err := sql.Open("sqlite", DSN(path, synchronous, "immediate", false))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	w.SetMaxIdleConns(1)
	w.SetConnMaxLifetime(0)

	r, err := sql.Open("sqlite", DSN(path, synchronous, "deferred", true))
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(4)
	r.SetMaxIdleConns(4)
	return &DB{Path: path, W: w, R: r, Stats: &Stats{}}, nil
}

// DSN builds a modernc.org/sqlite DSN with the spike's pragmas.
func DSN(path, synchronous, txlock string, readOnly bool) string {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous("+synchronous+")")
	if readOnly {
		q.Add("_pragma", "query_only(1)")
	}
	q.Set("_txlock", txlock)
	return "file:" + path + "?" + q.Encode()
}

// Close closes both pools.
func (d *DB) Close() error {
	return errors.Join(d.R.Close(), d.W.Close())
}

// Migrate creates the engine tables. Every process may call it.
func (d *DB) Migrate(ctx context.Context) error {
	return d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, engineSchema)
		return err
	})
}

// Write runs fn in one BEGIN IMMEDIATE transaction on the write connection.
// A SQLITE_BUSY result is counted, then retried up to 3 times so that a load
// run can finish; the count is what the criterion checks.
func (d *DB) Write(ctx context.Context, fn func(*sql.Tx) error) error {
	var err error
	for range 4 {
		if err = d.writeOnce(ctx, fn); err == nil || !IsBusy(err) {
			return err
		}
	}
	return err
}

func (d *DB) writeOnce(ctx context.Context, fn func(*sql.Tx) error) error {
	start := time.Now()
	tx, err := d.W.BeginTx(ctx, nil)
	if err != nil {
		return d.Note(fmt.Errorf("begin immediate: %w", err))
	}
	locked := time.Now()
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return d.Note(err)
	}
	if err := tx.Commit(); err != nil {
		return d.Note(fmt.Errorf("commit: %w", err))
	}
	d.Stats.WriteTxs.Add(1)
	d.Stats.record(locked.Sub(start), time.Since(locked))
	return nil
}

// Note counts err if it is SQLITE_BUSY or SQLITE_LOCKED and returns it.
func (d *DB) Note(err error) error {
	if IsBusy(err) {
		d.Stats.Busy.Add(1)
	}
	return err
}

// IsBusy reports whether err is SQLITE_BUSY or SQLITE_LOCKED (any extended code).
func IsBusy(err error) bool {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}
	code := se.Code() & 0xff
	return code == sqlite3.SQLITE_BUSY || code == sqlite3.SQLITE_LOCKED
}

// IsConstraint reports whether err is a constraint violation.
func IsConstraint(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_CONSTRAINT
}
