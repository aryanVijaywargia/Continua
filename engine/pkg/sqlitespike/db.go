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
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

//go:embed schema.sql
var engineSchema string

// Stats counts what the go/no-go criteria need: SQLITE_BUSY results and, for
// every write transaction in this process, the wait for the process's one
// write connection (pool), the wait for the file's write lock (BEGIN
// IMMEDIATE, the cross-process part) and the hold time.
type Stats struct {
	Busy     atomic.Int64
	WriteTxs atomic.Int64

	mu        sync.Mutex
	poolWaits []time.Duration
	lockWaits []time.Duration
	holds     []time.Duration
}

func (s *Stats) record(poolWait, lockWait, hold time.Duration) {
	s.mu.Lock()
	s.poolWaits = append(s.poolWaits, poolWait)
	s.lockWaits = append(s.lockWaits, lockWait)
	s.holds = append(s.holds, hold)
	s.mu.Unlock()
}

// Dist is p50, p99, max and the counts over 100 ms and over 1 s.
type Dist struct {
	P50, P99, Max     time.Duration
	Over100ms, Over1s int
}

func dist(samples []time.Duration) Dist {
	var d Dist
	d.P50, d.P99, d.Max = Percentiles(samples)
	for _, v := range samples {
		if v > 100*time.Millisecond {
			d.Over100ms++
		}
		if v > time.Second {
			d.Over1s++
		}
	}
	return d
}

// Summary returns the pool wait, lock wait and hold distributions.
func (s *Stats) Summary() (pool, lock, hold Dist) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return dist(s.poolWaits), dist(s.lockWaits), dist(s.holds)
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

	gate *os.File // optional cross-process write gate, see EnableWriteGate
}

// EnableWriteGate makes every write transaction take a blocking flock on
// <db>.write.lock before BEGIN IMMEDIATE. A process that waits in flock is
// woken by the kernel on release; a process that waits in SQLite's busy
// handler polls with sleeps of up to 100 ms and can lose to a busy writer in
// another process many times in a row. All processes on the file must enable
// the gate for it to help.
func (d *DB) EnableWriteGate() error {
	f, err := os.OpenFile(d.Path+".write.lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	d.gate = f
	return nil
}

// Open opens path in WAL mode with busy_timeout=5000. synchronous is FULL for
// engine history writes and NORMAL for ingest (the plan, section 6 item 5).
// pragmas (for example "cache_size(-16000)") apply to every connection.
func Open(path, synchronous string, pragmas ...string) (*DB, error) {
	w, err := sql.Open("sqlite", DSN(path, synchronous, "immediate", false, pragmas...))
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	w.SetMaxIdleConns(1)
	w.SetConnMaxLifetime(0)

	r, err := sql.Open("sqlite", DSN(path, synchronous, "deferred", true, pragmas...))
	if err != nil {
		_ = w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(4)
	r.SetMaxIdleConns(4)
	return &DB{Path: path, W: w, R: r, Stats: &Stats{}}, nil
}

// DSN builds a modernc.org/sqlite DSN with the spike's pragmas.
func DSN(path, synchronous, txlock string, readOnly bool, pragmas ...string) string {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous("+synchronous+")")
	for _, p := range pragmas {
		q.Add("_pragma", p)
	}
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
	conn, err := d.W.Conn(ctx)
	if err != nil {
		return d.Note(err)
	}
	defer conn.Close()
	gotConn := time.Now()
	if d.gate != nil {
		if err := syscall.Flock(int(d.gate.Fd()), syscall.LOCK_EX); err != nil {
			return err
		}
		defer func() { _ = syscall.Flock(int(d.gate.Fd()), syscall.LOCK_UN) }()
	}
	tx, err := conn.BeginTx(ctx, nil)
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
	d.Stats.record(gotConn.Sub(start), locked.Sub(gotConn), time.Since(locked))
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
