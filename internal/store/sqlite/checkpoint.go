package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	moderncsqlite "modernc.org/sqlite"
)

const (
	// checkpointPages is how many pages the writer puts into the WAL before the background
	// copies them into the database file. It is SQLite's own default.
	checkpointPages = 1000
	// checkpointPragmas configure the connection of the background. The pragmas of the
	// connection that runs a checkpoint decide how it syncs, so they are those of writePragmas.
	checkpointPragmas = "_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)&_pragma=checkpoint_fullfsync(1)"
)

// countPages counts the pages that the last holder of the write connection wrote to the WAL, and
// asks for a checkpoint when they are enough. The caller holds the connection.
func (s *Store) countPages(conn *sql.Conn) {
	var pages int64
	err := conn.Raw(func(driverConn any) error {
		written, _, err := driverConn.(moderncsqlite.DBStatus).Status(moderncsqlite.DBStatusCacheWrite, true)
		pages = s.walPages.Add(int64(written))
		return err
	})
	if err != nil {
		slog.Warn("sqlite_wal_pages_unknown", "path", s.path, "err", err)
		return
	}
	if pages < checkpointPages {
		return
	}
	select {
	case s.checkpoint <- struct{}{}:
		s.walPages.Add(-pages)
	default: // One is waiting. The next writer asks again.
	}
}

// checkpointLoop runs the checkpoints that countPages asks for, until Close. It closes
// checkpointsDone when it returns.
func (s *Store) checkpointLoop() {
	defer close(s.checkpointsDone)
	for {
		select {
		case <-s.stopBackground:
			return
		case <-s.checkpoint:
			left, err := s.copyWAL(context.Background())
			if err != nil {
				slog.Warn("sqlite_checkpoint_failed", "path", s.path, "err", err)
			}
			if left || err != nil {
				s.walPages.Add(checkpointPages) // the next writer asks again
			}
		}
	}
}

// copyWAL copies the pages of the WAL into the database file, and waits for nobody. left is true
// when a transaction that still reads an older state kept it from copying all that was there.
func (s *Store) copyWAL(ctx context.Context) (left bool, err error) {
	s.checkpointMu.Lock()
	defer s.checkpointMu.Unlock()
	var busy, pages, moved int
	if err := s.checkpoints.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &pages, &moved); err != nil {
		return false, fmt.Errorf("copy the WAL: %w", err)
	}
	return moved < pages, nil
}

// TruncateWAL copies the WAL into the database file and empties it, so that no old content of a
// page stays in it. busy is true when a reader, or another process, kept it from that. It holds the
// write connection: it blocks the writers while it waits for the readers, and a writer that waits
// for the connection does not run into its busy_timeout.
func (s *Store) TruncateWAL(ctx context.Context) (busy bool, err error) {
	err = s.withWriteConn(ctx, func(conn *sql.Conn) error {
		s.checkpointMu.Lock()
		defer s.checkpointMu.Unlock()
		var pages, moved int
		return conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &pages, &moved)
	})
	if err != nil {
		return false, fmt.Errorf("empty the WAL: %w", err)
	}
	return busy, nil
}
