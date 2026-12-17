// Package pg implements store.Store on Postgres, and applies the Postgres migrations.
//
// Until the engine moves to its own store in Phase 3 (#475), the engine control plane
// also uses the concrete *Store: internal/enginecontrol and internal/api's engine_*.go
// files run the engine's queries on Pool and their own statements in a transaction
// from Begin. The depguard rule store-boundary in .golangci.yml keeps every other
// platform package off this package.
package pg

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/continua-ai/continua/db/gen/go/platform"
	"github.com/continua-ai/continua/internal/store"
)

// Store implements store.Store on Postgres.
type Store struct {
	pool *pgxpool.Pool
	q    *platform.Queries
}

var _ store.Store = (*Store)(nil)

// New creates a new Store with the given connection pool.
func New(pool *pgxpool.Pool) *Store {
	return &Store{
		pool: pool,
		q:    platform.New(pool),
	}
}

// Pool returns the underlying connection pool. The engine control plane runs its own
// queries on it.
func (s *Store) Pool() *pgxpool.Pool {
	return s.pool
}

// Queries returns the sqlc queries over the pool. Tests seed rows through it.
func (s *Store) Queries() *platform.Queries {
	return s.q
}

// Begin starts a transaction. The engine control plane uses it, because it runs its own
// statements in the transaction through Tx.Tx; platform code uses WithTx.
func (s *Store) Begin(ctx context.Context) (*Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &Tx{
		tx: tx,
		q:  s.q.WithTx(tx),
	}, nil
}

// WithTx implements store.Store.
func (s *Store) WithTx(ctx context.Context, fn func(store.Tx) error) error {
	return s.inTx(ctx, func(tx *Tx) error { return fn(tx) })
}

func (s *Store) inTx(ctx context.Context, fn func(*Tx) error) error {
	tx, err := s.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if err := fn(tx); err != nil {
		return conflictOrErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return conflictOrErr(fmt.Errorf("commit transaction: %w", err))
	}
	return nil
}

// TryLock implements store.Store with a session-level advisory lock. Postgres binds
// the lock to the session that took it, so the lock keeps a pool connection until
// unlock releases the lock on that connection and returns it. Returning the connection
// without the release would hand the lock to its next borrower.
func (s *Store) TryLock(ctx context.Context, key int64) (unlock func(), ok bool, err error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("acquire lock connection: %w", err)
	}
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&ok); err != nil || !ok {
		conn.Release()
		if err != nil {
			return nil, false, fmt.Errorf("take lock %d: %w", key, err)
		}
		return nil, false, nil
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			var unlocked bool
			if err := conn.QueryRow(context.Background(), "SELECT pg_advisory_unlock($1)", key).Scan(&unlocked); err != nil {
				slog.Warn("store_unlock_failed", "key", key, "err", err)
			}
			conn.Release()
		})
	}, true, nil
}

// SQLSTATE codes that the store turns into its own errors.
const (
	sqlStateForeignKeyViolation  = "23503"
	sqlStateUniqueViolation      = "23505"
	sqlStateDeadlock             = "40P01"
	sqlStateSerializationFailure = "40001"
)

// conflictOrErr returns err as a *store.ConflictError when its chain holds a deadlock
// or a serialization failure, and unchanged otherwise.
func conflictOrErr(err error) error {
	switch code := sqlState(err); code {
	case sqlStateDeadlock, sqlStateSerializationFailure:
		return &store.ConflictError{Code: code, Err: err}
	}
	return err
}

// sqlState returns the SQLSTATE of the Postgres error in err's chain, or "".
func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}
