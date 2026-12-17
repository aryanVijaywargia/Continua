package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/internal/store"
)

const (
	// payloadBatch is how many rowids of spans, and how many changed spans, one batch of the
	// payload index reads at most. Those of other projects count too.
	payloadBatch = 500
	// payloadDeleteBatch is how many documents one write transaction deletes.
	payloadDeleteBatch = 2000
)

var _ store.PayloadStore = (*Store)(nil)

// IndexPayloads implements store.PayloadStore. Each batch is one write transaction, which
// reads the spans and writes their text, so no change of a span falls between the two.
func (s *Store) IndexPayloads(
	ctx context.Context, projectID uuid.UUID, redacted bool, clean func(string) string, budget time.Duration,
) (float64, error) {
	if s.write != nil {
		if err := s.preparePayloadIndex(ctx, projectID, redacted); err != nil {
			return 0, err
		}
		// An index that has read every span needs no write.
		if coverage, err := s.payloadCoverage(ctx, projectID, redacted); err != nil || coverage == 1 {
			return coverage, err
		}
		// Each call reads one batch at least.
		for done, deadline := false, time.Now().Add(budget); !done; done = done || !time.Now().Before(deadline) {
			err := s.writeTx(ctx, func(tx *Tx) (err error) {
				done, err = tx.indexPayloadBatch(ctx, projectID, redacted, clean)
				return err
			})
			if err != nil {
				return 0, fmt.Errorf("index payload text: %w", err)
			}
		}
	}
	return s.payloadCoverage(ctx, projectID, redacted)
}

// preparePayloadIndex makes the project's index one of the form. An index of the other form
// goes first: its state, then its documents, with their text.
func (s *Store) preparePayloadIndex(ctx context.Context, projectID uuid.UUID, redacted bool) error {
	state, err := s.q.GetPayloadState(ctx, projectID)
	if err == nil && (state.Redacted == 1) == redacted {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read the state of the payload index: %w", err)
	}
	if err == nil {
		if err := s.writeTx(ctx, func(tx *Tx) error { return tx.q.DeletePayloadState(ctx, projectID) }); err != nil {
			return fmt.Errorf("delete the payload index: %w", err)
		}
	}
	for deleted := int64(payloadDeleteBatch); deleted == payloadDeleteBatch; {
		err := s.writeTx(ctx, func(tx *Tx) (err error) {
			deleted, err = tx.q.DeleteSomePayloadDocs(ctx, platformsqlite.DeleteSomePayloadDocsParams{
				ProjectID: projectID, LimitCount: payloadDeleteBatch,
			})
			return err
		})
		if err != nil {
			return fmt.Errorf("delete the documents of the payload index: %w", err)
		}
	}
	err = s.writeTx(ctx, func(tx *Tx) error {
		return tx.q.CreatePayloadState(ctx, platformsqlite.CreatePayloadStateParams{ProjectID: projectID, Redacted: *boolInt(&redacted)})
	})
	if isForeignKeyViolation(err) {
		return store.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("create the payload index: %w", err)
	}
	return nil
}

// indexPayloadBatch indexes the spans whose payload changed, then the next payloadBatch
// rowids of spans. It reports done when the index has read every span, or when the index
// is no longer one of the form.
func (t *Tx) indexPayloadBatch(
	ctx context.Context, projectID uuid.UUID, redacted bool, clean func(string) string,
) (done bool, err error) {
	state, err := t.q.GetPayloadState(ctx, projectID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (state.Redacted == 1) != redacted {
		// Another call changed the form.
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the state: %w", err)
	}
	last, err := t.q.LastSpanRowid(ctx)
	if err != nil {
		return false, fmt.Errorf("read the last rowid: %w", err)
	}
	stale, err := t.q.ListStalePayloadSpans(ctx, platformsqlite.ListStalePayloadSpansParams{ProjectID: projectID, Limit: payloadBatch})
	if err != nil {
		return false, fmt.Errorf("list the changed spans: %w", err)
	}
	through := min(state.SpansThrough+payloadBatch, last)
	fresh, err := t.q.ListNewPayloadSpans(ctx, platformsqlite.ListNewPayloadSpansParams{
		After: state.SpansThrough, Through: through, ProjectID: projectID,
	})
	if err != nil {
		return false, fmt.Errorf("list the new spans: %w", err)
	}
	for _, span := range stale {
		if err := t.putPayload(ctx, projectID, span.RowID, store.PayloadText(clean, span.Input, span.Output)); err != nil {
			return false, err
		}
	}
	for _, span := range fresh {
		if err := t.putPayload(ctx, projectID, span.RowID, store.PayloadText(clean, span.Input, span.Output)); err != nil {
			return false, err
		}
	}
	err = t.q.AdvancePayloadState(ctx, platformsqlite.AdvancePayloadStateParams{
		SpansThrough: max(through, state.SpansThrough), RowsRead: int64(len(fresh)), ProjectID: projectID,
	})
	if err != nil {
		return false, fmt.Errorf("move the payload index: %w", err)
	}
	return len(stale) < payloadBatch && through >= last, nil
}

// putPayload stores the text of a span. A span without text has no document.
func (t *Tx) putPayload(ctx context.Context, projectID uuid.UUID, rowid int64, text string) error {
	if strings.TrimSpace(text) == "" {
		if err := t.q.DeletePayloadDoc(ctx, rowid); err != nil {
			return fmt.Errorf("delete a payload document: %w", err)
		}
		return nil
	}
	if err := t.q.PutPayloadText(ctx, platformsqlite.PutPayloadTextParams{SpanRowid: rowid, Text: text}); err != nil {
		return fmt.Errorf("index payload text: %w", err)
	}
	if err := t.q.PutPayloadDoc(ctx, platformsqlite.PutPayloadDocParams{SpanRowid: rowid, ProjectID: projectID}); err != nil {
		return fmt.Errorf("store a payload document: %w", err)
	}
	return nil
}

// payloadCoverage returns the part of the project's spans that its index of the form has
// read. Spans that changed since count as unread.
func (s *Store) payloadCoverage(ctx context.Context, projectID uuid.UUID, redacted bool) (float64, error) {
	spans, err := s.q.CountProjectSpans(ctx, projectID)
	if err != nil {
		return 0, fmt.Errorf("count the spans of the project: %w", err)
	}
	if spans == 0 {
		return 1, nil
	}
	state, err := s.q.GetPayloadState(ctx, projectID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (state.Redacted == 1) != redacted {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read the state of the payload index: %w", err)
	}
	stale, err := s.q.CountStalePayloadDocs(ctx, projectID)
	if err != nil {
		return 0, fmt.Errorf("count the changed spans: %w", err)
	}
	return float64(min(max(state.RowsRead-stale, 0), spans)) / float64(spans), nil
}
