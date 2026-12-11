package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/continua-ai/continua/db/gen/go/platform"
)

// Sentinel errors for store operations.
var (
	ErrNotFound = errors.New("store: record not found")
)

// Store provides database access for the platform.
type Store struct {
	pool *pgxpool.Pool
	q    *platform.Queries
}

// New creates a new Store with the given connection pool.
func New(pool *pgxpool.Pool) *Store {
	return &Store{
		pool: pool,
		q:    platform.New(pool),
	}
}

// Pool returns the underlying connection pool.
func (s *Store) Pool() *pgxpool.Pool {
	return s.pool
}

// Queries returns the sqlc queries instance.
func (s *Store) Queries() *platform.Queries {
	return s.q
}

// Begin starts a transaction with the default options.
func (s *Store) Begin(ctx context.Context) (*Tx, error) {
	return s.BeginTx(ctx, pgx.TxOptions{})
}

// BeginTx starts a new transaction with the given options.
//
//nolint:gocritic // pgx.TxOptions is a small config struct used idiomatically by value in pgx APIs.
func (s *Store) BeginTx(ctx context.Context, opts pgx.TxOptions) (*Tx, error) {
	tx, err := s.pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &Tx{
		tx: tx,
		q:  s.q.WithTx(tx),
	}, nil
}

// IsNotFound returns true if the error is ErrNotFound or pgx.ErrNoRows.
func IsNotFound(err error) bool {
	return errors.Is(err, ErrNotFound) || errors.Is(err, pgx.ErrNoRows)
}

// SQLSTATE codes that the store turns into its own errors.
const (
	sqlStateUniqueViolation      = "23505"
	sqlStateDeadlock             = "40P01"
	sqlStateSerializationFailure = "40001"
)

// ConflictCode returns the SQLSTATE of the deadlock or serialization failure in err's
// chain, or "" when err is not one. The database aborted the transaction for a conflict
// with a concurrent one, so a new attempt can succeed.
func ConflictCode(err error) string {
	switch code := sqlState(err); code {
	case sqlStateDeadlock, sqlStateSerializationFailure:
		return code
	}
	return ""
}

// sqlState returns the SQLSTATE of the Postgres error in err's chain, or "".
func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}
