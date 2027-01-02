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
	err := conn.Raw(func(driverConn any) error {
		written, _, err := driverConn.(moderncsqlite.DBStatus).Status(moderncsqlite.DBStatusCacheWrite, true)
		s.walPages += written
		return err
	})
	if err != nil {
		slog.Warn("sqlite_wal_pages_unknown", "path", s.path, "err", err)
		return
	}
	if s.walPages < checkpointPages {
		return
	}
	select {
	case s.checkpoint <- struct{}{}:
		s.walPages = 0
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
			if _, err := s.runCheckpoint(context.Background(), "PASSIVE"); err != nil {
				slog.Warn("sqlite_checkpoint_failed", "path", s.path, "err", err)
			}
		}
	}
}

// TruncateWAL copies the WAL into the database file and empties it, so that no old content of a
// page stays in it. busy is true when a reader or a writer kept it from that.
func (s *Store) TruncateWAL(ctx context.Context) (busy bool, err error) {
	return s.runCheckpoint(ctx, "TRUNCATE")
}

func (s *Store) runCheckpoint(ctx context.Context, mode string) (busy bool, err error) {
	s.checkpointMu.Lock()
	defer s.checkpointMu.Unlock()
	var pages, moved int
	if err := s.checkpoints.QueryRowContext(ctx, "PRAGMA wal_checkpoint("+mode+")").Scan(&busy, &pages, &moved); err != nil {
		return false, fmt.Errorf("checkpoint the WAL: %w", err)
	}
	return busy, nil
}
