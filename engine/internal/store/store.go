package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	"github.com/continua-ai/continua/engine/internal/config"
	enginemetrics "github.com/continua-ai/continua/engine/internal/metrics"
	enginenotify "github.com/continua-ai/continua/engine/internal/notify"
)

const (
	uniqueViolationSQLState = "23505"
	// dataExceptionSQLStateClass covers values a column type cannot hold, such
	// as a NUL byte in TEXT or a \u0000 escape in jsonb.
	dataExceptionSQLStateClass = "22"
)

var (
	ErrNotFound        = errors.New("engine store: record not found")
	ErrAlreadyExists   = errors.New("engine store: record already exists")
	ErrStaleClaim      = errors.New("engine store: stale claim")
	ErrStaleCheckpoint = errors.New("engine store: stale checkpoint")
	ErrInvariant       = errors.New("engine store: invariant violation")
)

type storeOps struct {
	db              enginedb.DBTX
	q               *enginedb.Queries
	projectFilter   *uuid.UUID
	metrics         *enginemetrics.Metrics
	completionGrace time.Duration
	notifyEnabled   bool
}

// Store provides engine database access backed by a dedicated pgx pool.
type Store struct {
	pool *pgxpool.Pool
	*storeOps
}

// Tx wraps an engine transaction and exposes the same business-operation methods
// as Store.
type Tx struct {
	tx pgx.Tx
	*storeOps
}

// New constructs a store around an existing pool.
func New(pool *pgxpool.Pool) *Store {
	return &Store{
		pool:     pool,
		storeOps: &storeOps{db: pool, q: enginedb.New(pool), notifyEnabled: true},
	}
}

// WithMetrics returns a store copy that records engine metrics.
func (s *Store) WithMetrics(metrics *enginemetrics.Metrics) *Store {
	if s == nil {
		return nil
	}
	return &Store{
		pool: s.pool,
		storeOps: &storeOps{
			db:              s.db,
			q:               s.q,
			projectFilter:   s.projectFilter,
			metrics:         metrics,
			completionGrace: s.completionGrace,
			notifyEnabled:   s.notifyEnabled,
		},
	}
}

func (s *Store) WithProjectFilter(projectID uuid.UUID) *Store {
	if s == nil {
		return nil
	}
	filter := projectID
	return &Store{
		pool: s.pool,
		storeOps: &storeOps{
			db:              s.db,
			q:               s.q,
			projectFilter:   &filter,
			metrics:         s.metrics,
			completionGrace: s.completionGrace,
			notifyEnabled:   s.notifyEnabled,
		},
	}
}

func (s *Store) WithLeaseCompletionGrace(d time.Duration) *Store {
	if s == nil {
		return nil
	}
	return &Store{
		pool: s.pool,
		storeOps: &storeOps{
			db:              s.db,
			q:               s.q,
			projectFilter:   s.projectFilter,
			metrics:         s.metrics,
			completionGrace: d,
			notifyEnabled:   s.notifyEnabled,
		},
	}
}

// WithNotifyDisabled returns a store copy that does not emit work notifications.
func (s *Store) WithNotifyDisabled() *Store {
	if s == nil {
		return nil
	}
	return &Store{
		pool: s.pool,
		storeOps: &storeOps{
			db:              s.db,
			q:               s.q,
			projectFilter:   s.projectFilter,
			metrics:         s.metrics,
			completionGrace: s.completionGrace,
			notifyEnabled:   false,
		},
	}
}

// Metrics returns the metrics recorder attached to the store.
func (o *storeOps) Metrics() *enginemetrics.Metrics {
	if o == nil {
		return nil
	}
	return o.metrics
}

func (o *storeOps) ProjectFilter() *uuid.UUID {
	if o == nil || o.projectFilter == nil {
		return nil
	}
	filter := *o.projectFilter
	return &filter
}

// NewPool constructs a pgx pool using the engine defaults from config.
func NewPool(ctx context.Context, cfg *config.Config) (*pgxpool.Pool, error) {
	poolConfig, err := pgxpool.ParseConfig(cfg.Database.URL)
	if err != nil {
		return nil, fmt.Errorf("parse engine database url: %w", err)
	}

	poolConfig.MaxConns = cfg.Database.MaxConns
	poolConfig.MinConns = cfg.Database.MinConns
	poolConfig.MaxConnLifetime = cfg.Database.MaxConnLifetime
	poolConfig.MaxConnIdleTime = cfg.Database.MaxConnIdleTime
	poolConfig.HealthCheckPeriod = cfg.Database.HealthCheckPeriod

	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("create engine database pool: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping engine database: %w", err)
	}

	return pool, nil
}

// Close closes the underlying pool.
func (s *Store) Close() {
	if s == nil || s.pool == nil {
		return
	}
	s.pool.Close()
}

// Pool exposes the underlying pgx pool.
func (s *Store) Pool() *pgxpool.Pool {
	return s.pool
}

// Queries exposes the generated sqlc query handle.
func (o *storeOps) Queries() *enginedb.Queries {
	return o.q
}

// BeginTx begins a new transaction with the provided options.
//
//nolint:gocritic // pgx.TxOptions is an idiomatic small config struct.
func (s *Store) BeginTx(ctx context.Context, opts pgx.TxOptions) (*Tx, error) {
	tx, err := s.pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}

	return &Tx{
		tx: tx,
		storeOps: &storeOps{
			db:              tx,
			q:               s.q.WithTx(tx),
			projectFilter:   s.projectFilter,
			metrics:         s.metrics,
			completionGrace: s.completionGrace,
			notifyEnabled:   s.notifyEnabled,
		},
	}, nil
}

func (o *storeOps) mutateAndNotify(
	ctx context.Context,
	channel string,
	mutate func(*enginedb.Queries) error,
) error {
	if !o.notifyEnabled {
		return mutate(o.q)
	}

	pool, directStoreWrite := o.db.(*pgxpool.Pool)
	if !directStoreWrite {
		if err := mutate(o.q); err != nil {
			return err
		}
		return enginenotify.Emit(ctx, o.db, channel)
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback(context.WithoutCancel(ctx))
	}()

	if err := mutate(o.q.WithTx(tx)); err != nil {
		return err
	}
	if err := enginenotify.Emit(ctx, tx, channel); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Commit commits the transaction.
func (tx *Tx) Commit(ctx context.Context) error {
	return tx.tx.Commit(ctx)
}

// Rollback rolls the transaction back.
func (tx *Tx) Rollback(ctx context.Context) error {
	return tx.tx.Rollback(ctx)
}

// Tx exposes the underlying pgx transaction.
func (tx *Tx) Tx() pgx.Tx {
	return tx.tx
}

// IsDataException reports whether Postgres rejected a value that its column
// type cannot hold.
func IsDataException(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, dataExceptionSQLStateClass)
}

func normalizeError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}

	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == uniqueViolationSQLState {
		return ErrAlreadyExists
	}

	return err
}

func normalizeStaleCheckpointError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrStaleCheckpoint
	}
	return normalizeError(err)
}

func mapResult[T any](value T, err error) (T, error) {
	if err != nil {
		var zero T
		return zero, normalizeError(err)
	}
	return value, nil
}

func mapStaleCheckpointResult[T any](value T, err error) (T, error) {
	if err != nil {
		var zero T
		return zero, normalizeStaleCheckpointError(err)
	}
	return value, nil
}

func leaseDurationMicros(duration time.Duration) int64 {
	return duration.Microseconds()
}

func nullableWorkerID(workerID string) *string {
	if workerID == "" {
		return nil
	}
	return &workerID
}
