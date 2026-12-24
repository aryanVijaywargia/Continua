package pg

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
)

// Tx implements store.Tx on a Postgres transaction.
type Tx struct {
	tx pgx.Tx
	q  *platform.Queries
}

var _ store.Tx = (*Tx)(nil)

// Commit commits the transaction.
func (t *Tx) Commit(ctx context.Context) error {
	return t.tx.Commit(ctx)
}

// Rollback rolls back the transaction.
func (t *Tx) Rollback(ctx context.Context) error {
	return t.tx.Rollback(ctx)
}

// Tx returns the underlying pgx.Tx. Tests run their own statements on it.
func (t *Tx) Tx() pgx.Tx {
	return t.tx
}
