package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/db/gen/go/platformsqlite"
	"github.com/aryanvijaywargia/continua/internal/ai/redact"
	"github.com/aryanvijaywargia/continua/internal/store"
)

const (
	// payloadBatch is how many rowids of spans, and how many changed spans, one batch of the
	// payload index reads at most. Those of other projects count too.
	payloadBatch = 200
	// payloadBatchBytes is about how many bytes of stored payload one batch reads at most:
	// redaction of 200 spans of 120 KB took 2.3 s.
	payloadBatchBytes = 1 << 20
	// payloadYield is how many times as long as a step held the write lock the catch-up
	// waits after it, so that an ingest gets the lock. Without a wait, a sequential ingest of
	// batches of 50 spans fell from 17,000 to 2,100 spans/s during a catch-up.
	payloadYield = 2
	// payloadDeleteBatch is how many documents one write transaction deletes.
	payloadDeleteBatch = 2000
	// payloadMergePages is how many pages of the payload index a batch merges at most.
	payloadMergePages = 500
)

var _ store.PayloadStore = (*Store)(nil)

// payloadSpan is the stored payload of a span, by rowid.
type payloadSpan = platformsqlite.ListNewPayloadSpansRow

// payloadForm is the form of an index in its state: 0 for the text as it is, and else the
// version of the rules that redacted it. So an index with secrets that older rules did not
// find is made again.
func payloadForm(redacted bool) int64 {
	if redacted {
		return redact.Version
	}
	return 0
}

// IndexPayloads implements store.PayloadStore. One catch-up runs for a project at a time,
// so two searches do not take the write lock twice as often. A second caller waits for the
// running one, which ends by its budget, and then only reads the coverage: a client that
// searches in a loop does not spin on it.
func (s *Store) IndexPayloads(
	ctx context.Context, projectID uuid.UUID, redacted bool, clean func(string) string, budget time.Duration,
) (float64, error) {
	if s.write != nil {
		lock, _ := s.payloadLocks.LoadOrStore(projectID, make(chan struct{}, 1))
		busy := lock.(chan struct{})
		select {
		case busy <- struct{}{}:
			err := s.catchUpPayloads(ctx, projectID, redacted, clean, time.Now().Add(budget))
			<-busy
			if err != nil {
				return 0, err
			}
		default:
			select {
			case busy <- struct{}{}:
				<-busy
			case <-ctx.Done():
				return 0, fmt.Errorf("wait for the payload index: %w", ctx.Err())
			}
		}
	}
	return s.payloadCoverage(ctx, projectID, redacted)
}

// catchUpPayloads makes the project's index one of the form, then indexes its spans until
// the index has read every span or deadline is near.
func (s *Store) catchUpPayloads(
	ctx context.Context, projectID uuid.UUID, redacted bool, clean func(string) string, deadline time.Time,
) error {
	ready, err := s.preparePayloadIndex(ctx, projectID, redacted, deadline)
	if err != nil || !ready {
		return err
	}
	// An index that has read every span needs no write.
	if coverage, err := s.payloadCoverage(ctx, projectID, redacted); err != nil || coverage == 1 {
		return err
	}
	_, err = payloadSteps(ctx, deadline, func() (bool, time.Duration, error) {
		return s.indexPayloadBatch(ctx, projectID, redacted, clean)
	})
	if err != nil {
		return fmt.Errorf("index payload text: %w", err)
	}
	return nil
}

// payloadSteps runs step until it reports done or deadline is near, and reports done. step
// also returns how long it held the write lock. payloadSteps runs step once at least, and
// waits payloadYield times as long as the lock was held after each step.
func payloadSteps(ctx context.Context, deadline time.Time, step func() (bool, time.Duration, error)) (bool, error) {
	for {
		start := time.Now()
		done, held, err := step()
		if err != nil || done {
			return done, err
		}
		wait := held * payloadYield
		if time.Since(start)+wait > time.Until(deadline) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// preparePayloadIndex makes the project's index one of the form, and reports whether it
// is. An index of the other form goes first: its state, then its documents, with their
// text, in steps until deadline.
func (s *Store) preparePayloadIndex(ctx context.Context, projectID uuid.UUID, redacted bool, deadline time.Time) (bool, error) {
	state, err := s.q.GetPayloadState(ctx, projectID)
	if err == nil && state.Redacted == payloadForm(redacted) {
		return true, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("read the state of the payload index: %w", err)
	}
	if err == nil {
		if err := s.writeTx(ctx, func(tx *Tx) error { return tx.q.DeletePayloadState(ctx, projectID) }); err != nil {
			return false, fmt.Errorf("delete the payload index: %w", err)
		}
	}
	done, err := payloadSteps(ctx, deadline, func() (bool, time.Duration, error) {
		var deleted int64
		start := time.Now()
		err := s.writeTx(ctx, func(tx *Tx) (err error) {
			deleted, err = tx.q.DeleteSomePayloadDocs(ctx, platformsqlite.DeleteSomePayloadDocsParams{
				ProjectID: projectID, LimitCount: payloadDeleteBatch,
			})
			return err
		})
		return deleted < payloadDeleteBatch, time.Since(start), err
	})
	if err != nil {
		return false, fmt.Errorf("delete the documents of the payload index: %w", err)
	}
	if !done {
		return false, nil
	}
	err = s.writeTx(ctx, func(tx *Tx) error {
		return tx.q.CreatePayloadState(ctx, platformsqlite.CreatePayloadStateParams{ProjectID: projectID, Redacted: payloadForm(redacted)})
	})
	if isForeignKeyViolation(err) {
		return false, store.ErrNotFound
	}
	if err != nil {
		return false, fmt.Errorf("create the payload index: %w", err)
	}
	return true, nil
}

// payloadRead is what one batch of the payload index reads: the spans whose payload
// changed, then the spans with a rowid in (state.SpansThrough, through].
type payloadRead struct {
	state   platformsqlite.FtsPayloadState
	stale   []payloadSpan
	fresh   []payloadSpan
	through int64
	// done is whether the batch reads every span that is left.
	done bool
}

// readPayloadBatch reads the next batch of the project's index with q: at most
// payloadBatch of each kind of span, and payloadBatchBytes of payload in all, but one span
// at least. It returns nil when the project has no index of the form.
func readPayloadBatch(ctx context.Context, q *platformsqlite.Queries, projectID uuid.UUID, redacted bool) (*payloadRead, error) {
	state, err := q.GetPayloadState(ctx, projectID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && state.Redacted != payloadForm(redacted) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the state: %w", err)
	}
	last, err := q.LastSpanRowid(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the last rowid: %w", err)
	}
	staleRows, err := q.ListStalePayloadSpans(ctx, platformsqlite.ListStalePayloadSpansParams{ProjectID: projectID, Limit: payloadBatch})
	if err != nil {
		return nil, fmt.Errorf("list the changed spans: %w", err)
	}
	read := &payloadRead{state: state, through: min(state.SpansThrough+payloadBatch, last)}
	bytes := 0
	for _, row := range staleRows {
		if bytes >= payloadBatchBytes {
			break
		}
		read.stale = append(read.stale, payloadSpan(row))
		bytes += payloadBytes(payloadSpan(row))
	}
	fresh, err := q.ListNewPayloadSpans(ctx, platformsqlite.ListNewPayloadSpansParams{
		After: state.SpansThrough, Through: read.through, ProjectID: projectID,
	})
	if err != nil {
		return nil, fmt.Errorf("list the new spans: %w", err)
	}
	for i, span := range fresh {
		if bytes >= payloadBatchBytes && (len(read.stale) > 0 || i > 0) {
			read.through = span.RowID - 1
			break
		}
		read.fresh = append(read.fresh, span)
		bytes += payloadBytes(span)
	}
	read.through = max(read.through, state.SpansThrough)
	read.done = len(read.stale) == len(staleRows) && len(staleRows) < payloadBatch && read.through >= last
	return read, nil
}

// payloadBytes returns the bytes of the stored payloads of span.
func payloadBytes(span payloadSpan) int {
	bytes := 0
	for _, part := range []*string{span.Input, span.Output} {
		if part != nil {
			bytes += len(*part)
		}
	}
	return bytes
}

// indexPayloadBatch indexes one batch of the project's spans. It reads and cleans them
// outside the write transaction, which redaction would hold for long; the transaction
// then indexes the spans that did not change in the meantime. It reports done when the
// index has read every span, or when the index is no longer one of the form, and how long
// the transaction took.
func (s *Store) indexPayloadBatch(
	ctx context.Context, projectID uuid.UUID, redacted bool, clean func(string) string,
) (bool, time.Duration, error) {
	read, err := readPayloadBatch(ctx, s.q, projectID, redacted)
	if err != nil || read == nil {
		return true, 0, err
	}
	texts := make(map[int64]string, len(read.stale)+len(read.fresh))
	for _, span := range slices.Concat(read.stale, read.fresh) {
		texts[span.RowID] = store.PayloadText(clean, span.Input, span.Output)
	}
	start := time.Now()
	err = s.writeTx(ctx, func(tx *Tx) error {
		return tx.writePayloadBatch(ctx, projectID, read, texts)
	})
	return read.done, time.Since(start), err
}

// writePayloadBatch stores texts, the text of each span of read by rowid, for each span
// whose payload is still the one that read has. A changed span that read took as changed
// stays so; a new one gets a document marked changed, which a later batch reads.
func (t *Tx) writePayloadBatch(ctx context.Context, projectID uuid.UUID, read *payloadRead, texts map[int64]string) error {
	state, err := t.q.GetPayloadState(ctx, projectID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && state != read.state {
		// The index went, or a span delete moved its cursor: the next batch reads again.
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the state: %w", err)
	}
	stale, err := t.q.ListStalePayloadSpans(ctx, platformsqlite.ListStalePayloadSpansParams{ProjectID: projectID, Limit: payloadBatch})
	if err != nil {
		return fmt.Errorf("list the changed spans: %w", err)
	}
	fresh, err := t.q.ListNewPayloadSpans(ctx, platformsqlite.ListNewPayloadSpansParams{
		After: state.SpansThrough, Through: read.through, ProjectID: projectID,
	})
	if err != nil {
		return fmt.Errorf("list the new spans: %w", err)
	}
	same := sameSpans(slices.Concat(read.stale, read.fresh))
	keep := map[int64]string{}
	var changed []int64
	for _, row := range stale {
		if same(payloadSpan(row)) {
			keep[row.RowID] = texts[row.RowID]
		}
	}
	for _, span := range fresh {
		if same(span) {
			keep[span.RowID] = texts[span.RowID]
		} else {
			changed = append(changed, span.RowID)
		}
	}
	if err := t.putPayloads(ctx, projectID, keep, changed); err != nil {
		return err
	}
	err = t.q.AdvancePayloadState(ctx, platformsqlite.AdvancePayloadStateParams{
		SpansThrough: read.through, RowsRead: int64(len(fresh)), ProjectID: projectID,
	})
	if err != nil {
		return fmt.Errorf("move the payload index: %w", err)
	}
	return nil
}

// sameSpans returns the function that reports whether a span is one of spans, with the
// same payload.
func sameSpans(spans []payloadSpan) func(payloadSpan) bool {
	byRowid := make(map[int64]payloadSpan, len(spans))
	for _, span := range spans {
		byRowid[span.RowID] = span
	}
	return func(span payloadSpan) bool {
		was, ok := byRowid[span.RowID]
		return ok && samePayload(was.Input, span.Input) && samePayload(was.Output, span.Output)
	}
}

// samePayload reports whether a and b are the same stored payload.
func samePayload(a, b *string) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}

// putPayloadTexts writes a JSON array of [span rowid, text] pairs to fts_payload. FTS5
// flushes the text that it holds in memory to a new segment at the start of each statement
// in a transaction, and with a statement for each span, the merges of those segments made
// one batch take seconds. sqlc reads no parameter of json_each.
const putPayloadTexts = `INSERT INTO fts_payload (rowid, text)
	SELECT CAST(json_extract(j.value, '$[0]') AS INTEGER), CAST(json_extract(j.value, '$[1]') AS TEXT)
	FROM json_each(?) AS j`

// putPayloads stores the text of each span, by rowid, and marks the spans of changed as
// changed. A span without text has no document. The text goes last, in one statement:
// each write to fts_payload_docs, whose triggers write to fts_payload, would also flush it.
func (t *Tx) putPayloads(ctx context.Context, projectID uuid.UUID, texts map[int64]string, changed []int64) error {
	pairs := make([][2]any, 0, len(texts))
	put := func(rowid int64, stale int64) error {
		// The delete takes the text of an earlier document with it.
		if err := t.q.DeletePayloadDoc(ctx, rowid); err != nil {
			return fmt.Errorf("delete a payload document: %w", err)
		}
		err := t.q.PutPayloadDoc(ctx, platformsqlite.PutPayloadDocParams{SpanRowid: rowid, ProjectID: projectID, Stale: stale})
		if err != nil {
			return fmt.Errorf("store a payload document: %w", err)
		}
		return nil
	}
	for rowid, text := range texts {
		if strings.TrimSpace(text) == "" {
			if err := t.q.DeletePayloadDoc(ctx, rowid); err != nil {
				return fmt.Errorf("delete a payload document: %w", err)
			}
			continue
		}
		if err := put(rowid, 0); err != nil {
			return err
		}
		pairs = append(pairs, [2]any{rowid, text})
	}
	for _, rowid := range changed {
		if err := put(rowid, 1); err != nil {
			return err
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
	if errors.Is(err, sql.ErrNoRows) || err == nil && state.Redacted != payloadForm(redacted) {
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
