package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/store"
)

const (
	conflictAttempts = 3
	// conflictBackoff is the backoff step between conflict retries. Retry n waits n
	// steps plus up to one step of jitter.
	conflictBackoff = 20 * time.Millisecond
)

// ErrWriteConflict reports that a batch lost a lock conflict with concurrent
// writers on every attempt. Nothing was written, and the client can resend the batch.
var ErrWriteConflict = errors.New("ingest kept conflicting with concurrent writes")

// ErrBatchKeyConflict reports that the batch key holds a stored batch whose records
// differ from this one. Nothing was written: new records need a new batch key (#379).
var ErrBatchKeyConflict = errors.New("batch_key holds a stored batch with other records")

// Service ingests batches. A batch is committed before Ingest returns.
type Service struct {
	store     store.Store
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
func NewService(s store.Store, processor *Processor) *Service {
	return &Service{store: s, processor: processor}
}

// Ingest processes a batch and returns once all writes are committed. A batch
// whose transaction loses a deadlock or serialization conflict runs again from the
// start, batch claim included; when every attempt loses, the error wraps
// ErrWriteConflict.
//
// A batch whose key is already stored is a duplicate, and writes nothing, when its
// payload hash matches the stored batch's. When the hashes differ, Ingest fails with
// ErrBatchKeyConflict. A batch stored before ingest kept hashes has none, so any
// batch with its key is a duplicate.
func (s *Service) Ingest(ctx context.Context, projectID uuid.UUID, req *IngestRequest) (*IngestResponse, error) {
	if err := s.processor.Validate(req); err != nil {
		return nil, err
	}
	hash, err := payloadHash(req)
	if err != nil {
		return nil, err
	}

	var resp *IngestResponse
	err = retryOnConflict(ctx, projectID, req.BatchKey, func() error {
		var err error
		resp, err = s.ingestOnce(ctx, projectID, req, hash)
		return err
	})
	return resp, err
}

// payloadHash returns the SHA-256, hex-encoded, of the batch's JSON encoding. The
// encoding sorts object keys and drops whitespace, so a resend that orders or spaces
// the same records differently has the same hash. It encodes a copy with every time in
// UTC, so a resend that writes the same instants with another zone offset has it too.
func payloadHash(req *IngestRequest) (string, error) {
	batch := *req
	batch.Traces = slices.Clone(req.Traces)
	for i := range batch.Traces {
		trace := &batch.Traces[i]
		trace.StartTime, trace.EndTime = utcPtr(trace.StartTime), utcPtr(trace.EndTime)
	}
	batch.Spans = slices.Clone(req.Spans)
	for i := range batch.Spans {
		span := &batch.Spans[i]
		span.StartTime, span.EndTime = span.StartTime.UTC(), utcPtr(span.EndTime)
	}
	batch.Events = slices.Clone(req.Events)
	for i := range batch.Events {
		batch.Events[i].EventTs = utcPtr(batch.Events[i].EventTs)
	}
	encoded, err := json.Marshal(&batch)
	if err != nil {
		return "", fmt.Errorf("encode batch for its payload hash: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	utc := t.UTC()
	return &utc
}

// ingestOnce claims and processes a batch in one transaction. A failed attempt rolls
// back its claim along with every other write, so the next attempt claims afresh and
// reports a duplicate only if another request committed the same batch key meanwhile.
func (s *Service) ingestOnce(ctx context.Context, projectID uuid.UUID, req *IngestRequest, hash string) (*IngestResponse, error) {
	var resp *IngestResponse
	err := s.store.WithTx(ctx, func(tx store.Tx) error {
		claim, err := tx.ClaimBatch(ctx, projectID, req.BatchKey, hash)
		if err != nil {
			return fmt.Errorf("failed to claim batch: %w", err)
		}

		if !claim.Inserted {
			if claim.PayloadHash != nil && *claim.PayloadHash != hash {
				return fmt.Errorf("%w: batch_key %q is batch %s", ErrBatchKeyConflict, req.BatchKey, claim.ID)
			}
			resp = &IngestResponse{
				Status:   string(IngestStatusDuplicate),
				BatchKey: req.BatchKey,
				BatchID:  claim.ID,
			}
			return nil
		}

		result, err := s.processor.ProcessBatch(ctx, tx, projectID, req)
		if err != nil {
			return err
		}
		resp = &IngestResponse{
			Status:        string(IngestStatusOK),
			BatchKey:      req.BatchKey,
			BatchID:       claim.ID,
			TraceCount:    result.TraceCount,
			SpanCount:     result.SpanCount,
			EventCount:    result.EventCount,
			AcceptedCount: result.AcceptedCount,
			RejectedCount: result.RejectedCount,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	event := "batch_processing_completed"
	if resp.Status == string(IngestStatusDuplicate) {
		event = "batch_duplicate"
	}
	slog.Info(event,
		"batch_id", resp.BatchID,
		"batch_key", req.BatchKey,
		"project_id", projectID,
	)
	return resp, nil
}

// retryOnConflict runs op up to conflictAttempts times while it fails with a
// *store.ConflictError, such as a deadlock. Ingest locks rows in one global order, so
// ingest batches never deadlock each other, but other writers do not follow it: engine
// run termination and project deletion can still close a cycle with a batch, and the
// database then aborts one transaction. Each retry waits a short jittered backoff, so
// the winner can commit first.
func retryOnConflict(ctx context.Context, projectID uuid.UUID, batchKey string, op func() error) error {
	for attempt := 1; ; attempt++ {
		err := op()
		var conflict *store.ConflictError
		if !errors.As(err, &conflict) {
			return err
		}
		code := conflict.Code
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

// IsValidationError reports whether err, or any error it wraps, is a
// *ValidationError. Handlers use it to choose 400 over 500.
func IsValidationError(err error) bool {
	var ve *ValidationError
	return errors.As(err, &ve)
}
