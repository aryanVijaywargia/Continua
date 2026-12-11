package ingest

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/continua-ai/continua/internal/store"
)

const (
	conflictAttempts = 3
	// conflictBackoff is the backoff step between conflict retries. Retry n waits n
	// steps plus up to one step of jitter.
	conflictBackoff = 20 * time.Millisecond

	sqlStateDeadlock             = "40P01"
	sqlStateSerializationFailure = "40001"
)

// ErrWriteConflict reports that a batch lost a lock conflict with concurrent
// writers on every attempt. Nothing was written, and the client can resend the batch.
var ErrWriteConflict = errors.New("ingest kept conflicting with concurrent writes")

// Service ingests batches. A batch is committed before Ingest returns.
type Service struct {
	store     *store.Store
	processor *Processor
}

// ValidationError represents a batch validation error.
type ValidationError struct {
	Errors []string
}

func (e *ValidationError) Error() string {
	if len(e.Errors) == 0 {
		return "validation failed"
	}
	return fmt.Sprintf("validation failed: %s", e.Errors[0])
}

// NewService creates a new ingest service.
func NewService(s *store.Store, processor *Processor) *Service {
	return &Service{store: s, processor: processor}
}

// Ingest processes a batch and returns once all writes are committed. A batch
// whose transaction loses a deadlock or serialization conflict runs again from the
// start, batch claim included; when every attempt loses, the error wraps
// ErrWriteConflict.
func (s *Service) Ingest(ctx context.Context, projectID uuid.UUID, req *IngestRequest) (*IngestResponse, error) {
	if err := s.processor.Validate(req); err != nil {
		return nil, err
	}

	var resp *IngestResponse
	err := retryOnConflict(ctx, projectID, req.BatchKey, func() error {
		var err error
		resp, err = s.ingestOnce(ctx, projectID, req)
		return err
	})
	return resp, err
}

// ingestOnce claims and processes a batch in one transaction. A failed attempt rolls
// back its claim along with every other write, so the next attempt claims afresh and
// reports a duplicate only if another request committed the same batch key meanwhile.
func (s *Service) ingestOnce(ctx context.Context, projectID uuid.UUID, req *IngestRequest) (*IngestResponse, error) {
	tx, err := s.store.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	claim, err := tx.ClaimBatch(ctx, projectID, req.BatchKey)
	if err != nil {
		return nil, fmt.Errorf("failed to claim batch: %w", err)
	}

	if !claim.Inserted {
		slog.Info("batch_duplicate",
			"batch_id", claim.ID,
			"batch_key", req.BatchKey,
			"project_id", projectID,
		)
		return &IngestResponse{
			Status:   string(IngestStatusDuplicate),
			BatchKey: req.BatchKey,
			BatchID:  claim.ID,
		}, nil
	}

	result, err := s.processor.ProcessBatch(ctx, tx, projectID, req)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	slog.Info("batch_processing_completed",
		"batch_id", claim.ID,
		"batch_key", req.BatchKey,
		"project_id", projectID,
	)

	return &IngestResponse{
		Status:        string(IngestStatusOK),
		BatchKey:      req.BatchKey,
		BatchID:       claim.ID,
		TraceCount:    result.TraceCount,
		SpanCount:     result.SpanCount,
		EventCount:    result.EventCount,
		AcceptedCount: result.AcceptedCount,
		RejectedCount: result.RejectedCount,
	}, nil
}

// retryOnConflict runs op up to conflictAttempts times while it fails with a deadlock
// or serialization failure. Ingest locks rows in one global order, so ingest batches
// never deadlock each other, but other writers do not follow it: engine run
// termination and project deletion can still close a cycle with a batch, and Postgres
// then aborts one transaction. Each retry waits a short jittered backoff, so the
// winner can commit first.
func retryOnConflict(ctx context.Context, projectID uuid.UUID, batchKey string, op func() error) error {
	for attempt := 1; ; attempt++ {
		err := op()
		code := conflictSQLState(err)
		if code == "" {
			return err
		}
		if attempt == conflictAttempts {
			return fmt.Errorf("%w: %d attempts, last SQLSTATE %s: %w", ErrWriteConflict, attempt, code, err)
		}

		slog.Warn("ingest_conflict_retry",
			"batch_key", batchKey,
			"project_id", projectID,
			"attempt", attempt,
			"sqlstate", code,
			"err", err,
		)
		backoff := time.NewTimer(time.Duration(attempt)*conflictBackoff + rand.N(conflictBackoff))
		select {
		case <-ctx.Done():
			backoff.Stop()
			return fmt.Errorf("ingest retry after SQLSTATE %s: %w", code, ctx.Err())
		case <-backoff.C:
		}
	}
}

// conflictSQLState returns the SQLSTATE of the deadlock or serialization failure in
// err's chain, or "" when err is not one.
func conflictSQLState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == sqlStateDeadlock || pgErr.Code == sqlStateSerializationFailure) {
		return pgErr.Code
	}
	return ""
}

// IsValidationError reports whether err, or any error it wraps, is a
// *ValidationError. Handlers use it to choose 400 over 500.
func IsValidationError(err error) bool {
	var ve *ValidationError
	return errors.As(err, &ve)
}
