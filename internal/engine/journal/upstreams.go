package journal

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"

	"github.com/aryanvijaywargia/continua/db/gen/go/enginesqlite"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// rewriteExecutors writes the executors anew, with the rows that go when an executor goes. With
// secure_delete, that also removes the copies of a row that its updates left in the free space of
// the pages. VACUUM would do the same, but it changes the rowids that the search index has.
var rewriteExecutors = []string{
	"CREATE TEMP TABLE copied_executors AS SELECT * FROM engine_executors",
	"CREATE TEMP TABLE copied_withdrawn_calls AS SELECT * FROM engine_withdrawn_calls",
	"DELETE FROM engine_executors",
	"INSERT INTO engine_executors SELECT * FROM copied_executors",
	"INSERT INTO engine_withdrawn_calls SELECT * FROM copied_withdrawn_calls",
	"DROP TABLE copied_executors",
	"DROP TABLE copied_withdrawn_calls",
}

// SealUpstreams replaces each upstream hash that an older continua stored as it came by what seal
// makes of it, and removes the old ones from the SQLite file and its WAL.
func (s *Store) SealUpstreams(ctx context.Context, seal func(hash string) string) error {
	sealed := 0
	err := s.db.WithEngineTx(ctx, func(tx *sql.Tx, _ store.Tx) error {
		q := enginesqlite.New(tx)
		rows, err := q.ListPlainUpstreams(ctx)
		if err != nil || len(rows) == 0 {
			return err
		}
		sealed = len(rows)
		if _, err := tx.ExecContext(ctx, "PRAGMA secure_delete=ON"); err != nil {
			return err
		}
		defer func() { _, _ = tx.ExecContext(ctx, "PRAGMA secure_delete=OFF") }() // it only costs time
		for i := range rows {
			hash := seal(*rows[i].UpstreamSha256)
			if err := q.SetUpstreamHash(ctx, enginesqlite.SetUpstreamHashParams{
				ExecutorID: rows[i].ExecutorID, UpstreamSha256: &hash,
			}); err != nil {
				return fmt.Errorf("executor %q: %w", rows[i].ExecutorID, err)
			}
		}
		for _, statement := range rewriteExecutors {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("%s: %w", statement, err)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("seal the upstream hashes: %w", err)
	}
	if sealed == 0 {
		return nil
	}
	var busy, pages, moved int
	if err := s.db.WriteDB().QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &pages, &moved); err != nil || busy != 0 {
		// Another process reads the file. A later checkpoint overwrites the old hashes.
		slog.WarnContext(ctx, "engine_old_upstream_hashes_in_wal", "busy", busy, "error", err)
	}
	return nil
}
