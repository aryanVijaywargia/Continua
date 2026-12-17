package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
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
	// payload index reads at most. Those of other projects count too. A batch of 200 holds
	// the write lock for about 30 ms with redaction.
	payloadBatch = 200
	// payloadYield is how many times the duration of a batch the catch-up waits after it, so
	// that an ingest gets the write lock. With 2, a sequential ingest of batches of 50 spans
	// kept about 15,000 spans/s during a catch-up of 100,000 spans, and 2,100 without a wait.
	payloadYield = 2
	// payloadDeleteBatch is how many documents one write transaction deletes.
	payloadDeleteBatch = 2000
	// payloadMergePages is how many pages of the payload index a batch merges at most.
	payloadMergePages = 500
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
		for done, deadline := false, time.Now().Add(budget); !done; {
			start := time.Now()
			err := s.writeTx(ctx, func(tx *Tx) (err error) {
				done, err = tx.indexPayloadBatch(ctx, projectID, redacted, clean)
				return err
			})
			if err != nil {
				return 0, fmt.Errorf("index payload text: %w", err)
			}
			if done || time.Since(start)*(payloadYield+1) > time.Until(deadline) {
				break
			}
			select {
			case <-ctx.Done():
				return 0, fmt.Errorf("index payload text: %w", ctx.Err())
			case <-time.After(time.Since(start) * payloadYield):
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
	texts := make(map[int64]string, len(stale)+len(fresh))
	for _, span := range stale {
		texts[span.RowID] = store.PayloadText(clean, span.Input, span.Output)
	}
	for _, span := range fresh {
		texts[span.RowID] = store.PayloadText(clean, span.Input, span.Output)
	}
	if err := t.putPayloads(ctx, projectID, texts); err != nil {
		return false, err
	}
	err = t.q.AdvancePayloadState(ctx, platformsqlite.AdvancePayloadStateParams{
		SpansThrough: max(through, state.SpansThrough), RowsRead: int64(len(fresh)), ProjectID: projectID,
	})
	if err != nil {
		return false, fmt.Errorf("move the payload index: %w", err)
	}
	return len(stale) < payloadBatch && through >= last, nil
}

// putPayloadTexts writes a JSON array of [span rowid, text] pairs to fts_payload. FTS5
// flushes the text that it holds in memory to a new segment at the start of each statement
// in a transaction, and with a statement for each span, the merges of those segments made
// one batch take seconds. sqlc reads no parameter of json_each.
const putPayloadTexts = `INSERT INTO fts_payload (rowid, text)
	SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER), CAST(json_extract(j.value, '$[1]') AS TEXT)
	FROM json_each(?) AS j`

// putPayloads stores the text of each span, by rowid. A span without text has no
// document. The text goes last, in one statement: each write to fts_payload_docs, whose
// triggers write to fts_payload, would also flush it.
func (t *Tx) putPayloads(ctx context.Context, projectID uuid.UUID, texts map[int64]string) error {
	for rowid, text := range texts {
		// The delete takes the text of an earlier document with it.
		if err := t.q.DeletePayloadDoc(ctx, rowid); err != nil {
			return fmt.Errorf("delete a payload document: %w", err)
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		if err := t.q.PutPayloadDoc(ctx, platformsqlite.PutPayloadDocParams{SpanRowid: rowid, ProjectID: projectID}); err != nil {
			return fmt.Errorf("store a payload document: %w", err)
		}
	}
	pairs := make([][2]any, 0, len(texts))
	for rowid, text := range texts {
		if strings.TrimSpace(text) != "" {
			pairs = append(pairs, [2]any{rowid, text})
		}
	}
	encoded, err := json.Marshal(pairs)
	if err != nil {
		return fmt.Errorf("encode payload text: %w", err)
	}
	if _, err := t.sql.ExecContext(ctx, putPayloadTexts, string(encoded)); err != nil {
		return fmt.Errorf("index payload text: %w", err)
	}
	if _, err := t.sql.ExecContext(ctx, "INSERT INTO fts_payload (fts_payload, rank) VALUES ('merge', ?)", payloadMergePages); err != nil {
		return fmt.Errorf("merge the payload index: %w", err)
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
