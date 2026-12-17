package sqlite

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/google/uuid"
	// Installs sqlite-vec, whose vec_distance_cosine the semantic search uses, on each
	// connection. It adds 0.3 MB to the binary and no memory that a measurement shows.
	_ "modernc.org/sqlite/vec"

	"github.com/continua-ai/continua/db/gen/go/platformsqlite"
	"github.com/continua-ai/continua/internal/store"
)

const (
	// vecWindow is how many rowids of spans, and of traces, a batch of the vector index
	// reads at most. Those of other projects count too.
	vecWindow = 2000
	// vecDeleteBatch is how many documents one write transaction deletes. A batch takes
	// about 10 ms, and ingest can write between two of them.
	vecDeleteBatch = 1000
)

var _ store.VecStore = (*Store)(nil)

// vecState returns the state of the project's index, or store.ErrNotFound when it has none
// of spec.
func vecState(ctx context.Context, q *platformsqlite.Queries, projectID uuid.UUID, spec store.VecSpec) (platformsqlite.SpanVecState, error) {
	state, err := q.GetVecState(ctx, projectID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (state.Model != spec.Model || (state.Redacted == 1) != spec.Redacted) {
		return platformsqlite.SpanVecState{}, store.ErrNotFound
	}
	if err != nil {
		return platformsqlite.SpanVecState{}, fmt.Errorf("read the state of the vector index: %w", err)
	}
	return state, nil
}

// PrepareVecIndex implements store.VecStore.
func (s *Store) PrepareVecIndex(ctx context.Context, projectID uuid.UUID, spec store.VecSpec, dim int) error {
	state, err := vecState(ctx, s.q, projectID, spec)
	if err == nil && state.Dim == int64(dim) {
		return nil
	}
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if err := s.DeleteVecIndex(ctx, projectID); err != nil {
		return err
	}
	return s.writeTx(ctx, func(tx *Tx) error {
		// Another process can have made the same index since the read.
		if _, err := vecState(ctx, tx.q, projectID, spec); !errors.Is(err, store.ErrNotFound) {
			return err
		}
		// The clock keeps the generation apart from those of a deleted index.
		err := tx.q.CreateVecState(ctx, platformsqlite.CreateVecStateParams{
			ProjectID: projectID, Model: spec.Model, Dim: int64(dim), Redacted: *boolInt(&spec.Redacted), Generation: tx.now,
		})
		if isForeignKeyViolation(err) {
			return store.ErrNotFound
		}
		return err
	})
}

// DeleteVecIndex implements store.VecStore. The state goes first, so a delete that stops
// half way leaves documents that no search reads and that PrepareVecIndex deletes.
func (s *Store) DeleteVecIndex(ctx context.Context, projectID uuid.UUID) error {
	if err := s.writeTx(ctx, func(tx *Tx) error { return tx.q.DeleteVecState(ctx, projectID) }); err != nil {
		return fmt.Errorf("delete the vector index: %w", err)
	}
	for deleted := int64(vecDeleteBatch); deleted == vecDeleteBatch; {
		err := s.writeTx(ctx, func(tx *Tx) (err error) {
			deleted, err = tx.q.DeleteSomeVecDocs(ctx, platformsqlite.DeleteSomeVecDocsParams{ProjectID: projectID, LimitCount: vecDeleteBatch})
			return err
		})
		if err != nil {
			return fmt.Errorf("delete the documents of the vector index: %w", err)
		}
	}
	return nil
}

// AddAIUsage implements store.VecStore.
func (s *Store) AddAIUsage(ctx context.Context, usage *store.AIUsage) error {
	return s.writeTx(ctx, func(tx *Tx) error { return tx.q.AddAIUsage(ctx, platformsqlite.AddAIUsageParams(*usage)) })
}

// VecIndex implements store.VecStore.
func (s *Store) VecIndex(ctx context.Context, projectID uuid.UUID, spec store.VecSpec) (store.VecIndex, error) {
	state, err := vecState(ctx, s.q, projectID, spec)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.VecIndex{}, err
	}
	hasIndex, existsErr := s.q.HasVecIndex(ctx, projectID)
	if existsErr != nil {
		return store.VecIndex{}, fmt.Errorf("look for a vector index: %w", existsErr)
	}
	index := store.VecIndex{Stored: hasIndex == 1}
	var stale int64
	if err == nil {
		last, err := s.q.LastRowids(ctx)
		if err != nil {
			return store.VecIndex{}, fmt.Errorf("read the last rowids: %w", err)
		}
		docs, err := s.q.CountVecDocs(ctx, projectID)
		if err != nil {
			return store.VecIndex{}, fmt.Errorf("count the documents of the vector index: %w", err)
		}
		index.Docs, index.Skipped, stale = docs.Docs, docs.Skipped, docs.Stale
		if stale == 0 && state.SpansThrough >= last.Spans && state.TracesThrough >= last.Traces {
			index.Coverage = 1
			return index, nil
		}
	}

	rows, err := s.q.CountProjectRows(ctx, projectID)
	if err != nil {
		return store.VecIndex{}, fmt.Errorf("count the spans of the project: %w", err)
	}
	if rows == 0 {
		index.Coverage = 1
		return index, nil
	}
	sample, err := s.q.SampleVecDocs(ctx, platformsqlite.SampleVecDocsParams{MaxText: store.MaxVecText, ProjectID: projectID})
	if err != nil {
		return store.VecIndex{}, fmt.Errorf("sample the documents of the project: %w", err)
	}
	read := min(max(state.RowsRead-stale, 0), rows)
	index.Coverage = float64(read) / float64(rows)
	index.RemainingDocs = int64(math.Ceil(float64(rows-read) * sample.DocsPerSpan))
	index.RemainingBytes = int64(math.Ceil(float64(rows-read) * sample.BytesPerSpan))
	return index, nil
}

// NextVecBatch implements store.VecStore. The stale documents come first, then new traces,
// then new spans.
func (s *Store) NextVecBatch(ctx context.Context, projectID uuid.UUID, spec store.VecSpec, limit int) (store.VecBatch, error) {
	// One transaction reads one state of the file.
	tx, err := s.read.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return store.VecBatch{}, fmt.Errorf("begin the read of a batch: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	state, err := vecState(ctx, q, projectID, spec)
	if err != nil {
		return store.VecBatch{}, err
	}
	last, err := q.LastRowids(ctx)
	if err != nil {
		return store.VecBatch{}, fmt.Errorf("read the last rowids: %w", err)
	}
	ids, err := q.ListStaleVecDocs(ctx, platformsqlite.ListStaleVecDocsParams{ProjectID: projectID, Limit: int64(limit)})
	if err != nil {
		return store.VecBatch{}, fmt.Errorf("list the changed documents: %w", err)
	}

	batch := store.VecBatch{ProjectID: projectID, Dim: int(state.Dim), Generation: state.Generation, LastSpan: last.Spans}
	next := &batch.Next
	next.TracesThrough = min(state.TracesThrough+vecWindow, last.Traces)
	traces, err := q.ListNewVecTraces(ctx, platformsqlite.ListNewVecTracesParams{
		After: state.TracesThrough, Through: next.TracesThrough, ProjectID: projectID,
	})
	if err != nil {
		return store.VecBatch{}, fmt.Errorf("list the new traces: %w", err)
	}
	for _, rowid := range traces {
		if len(ids) == limit {
			next.TracesThrough = rowid - 1
			break
		}
		// A row that changed before the index read it is in the list of the changed ones too.
		if !slices.Contains(ids, -rowid) {
			ids = append(ids, -rowid)
		}
		next.RowsRead++
	}
	next.SpansThrough = min(state.SpansThrough+vecWindow, last.Spans)
	spans, err := q.ListNewVecSpans(ctx, platformsqlite.ListNewVecSpansParams{
		After: state.SpansThrough, Through: next.SpansThrough, ProjectID: projectID,
	})
	if err != nil {
		return store.VecBatch{}, fmt.Errorf("list the new spans: %w", err)
	}
	for _, span := range spans {
		if len(ids) == limit {
			next.SpansThrough = span.RowID - 1
			break
		}
		if span.HasDoc == 1 && !slices.Contains(ids, span.RowID) {
			ids = append(ids, span.RowID)
		}
		next.RowsRead++
	}
	batch.Done = len(ids) < limit && next.TracesThrough == last.Traces && next.SpansThrough == last.Spans

	for _, id := range ids {
		doc, err := vecDoc(ctx, q, projectID, id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			batch.Removed = append(batch.Removed, id)
		case err != nil:
			return store.VecBatch{}, fmt.Errorf("read the text of document %d: %w", id, err)
		default:
			batch.Docs = append(batch.Docs, doc)
		}
	}
	return batch, nil
}

// vecDoc reads the text of a document. It fails with sql.ErrNoRows when the span or the
// trace gets no document.
func vecDoc(ctx context.Context, q *platformsqlite.Queries, projectID uuid.UUID, id int64) (store.VecDoc, error) {
	if id < 0 {
		row, err := q.GetVecTrace(ctx, platformsqlite.GetVecTraceParams{TraceRowid: -id, ProjectID: projectID})
		if err != nil {
			return store.VecDoc{}, err
		}
		if orEmpty(row.Name) == "" && orEmpty(row.FirstError) == "" {
			return store.VecDoc{}, sql.ErrNoRows
		}
		return store.VecDoc{
			ID: id, TraceRowID: -id, Name: orEmpty(row.Name), Message: orEmpty(row.FirstError),
			Hash: row.ContentHash, Skipped: row.Skipped == 1,
		}, nil
	}
	row, err := q.GetVecSpan(ctx, platformsqlite.GetVecSpanParams{SpanRowid: id, ProjectID: projectID})
	if err != nil {
		return store.VecDoc{}, err
	}
	return store.VecDoc{
		ID: id, TraceRowID: row.TraceRowid, Version: row.Version, Name: row.Name, Message: orEmpty(row.StatusMessage),
		Input: orEmpty(row.Input), Output: orEmpty(row.Output), Hash: row.ContentHash, Skipped: row.Skipped == 1,
	}, nil
}

func orEmpty(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

// SaveVecBatch implements store.VecStore.
func (s *Store) SaveVecBatch(ctx context.Context, batch *store.VecBatch) (saved bool, err error) {
	err = s.writeTx(ctx, func(tx *Tx) error {
		// A rowid that the batch read still names the same row while the generation holds.
		advanced, err := tx.q.AdvanceVecState(ctx, platformsqlite.AdvanceVecStateParams{
			SpansThrough: batch.Next.SpansThrough, TracesThrough: batch.Next.TracesThrough, RowsRead: batch.Next.RowsRead,
			ProjectID: batch.ProjectID, Generation: batch.Generation,
		})
		if err != nil || advanced == 0 {
			return err
		}
		saved = true
		for _, id := range batch.Removed {
			if err := tx.removeVecDoc(ctx, batch.ProjectID, id); err != nil {
				return err
			}
		}
		for i := range batch.Docs {
			if err := tx.putVecDoc(ctx, batch.ProjectID, &batch.Docs[i]); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("save a batch of the vector index: %w", err)
	}
	return saved, nil
}

// removeVecDoc deletes a document, unless its row gets one since the batch read it.
func (t *Tx) removeVecDoc(ctx context.Context, projectID uuid.UUID, id int64) error {
	doc, err := vecDoc(ctx, t.q, projectID, id)
	if errors.Is(err, sql.ErrNoRows) {
		return t.q.DeleteVecDoc(ctx, id)
	}
	if err != nil {
		return err
	}
	return t.q.PutVecDoc(ctx, platformsqlite.PutVecDocParams{
		DocID: id, ProjectID: projectID, TraceRowid: doc.TraceRowID, ContentHash: doc.Hash, Stale: 1, Skipped: *boolInt(&doc.Skipped),
	})
}

// putVecDoc stores doc, unless its row is gone. A row that changed since the batch read it
// leaves the document stale.
func (t *Tx) putVecDoc(ctx context.Context, projectID uuid.UUID, doc *store.VecDoc) error {
	stale, err := t.vecDocChanged(ctx, projectID, doc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := t.q.PutVecDoc(ctx, platformsqlite.PutVecDocParams{
		DocID: doc.ID, ProjectID: projectID, TraceRowid: doc.TraceRowID, ContentHash: doc.Hash,
		Stale: *boolInt(&stale), Skipped: *boolInt(&doc.Skipped),
	}); err != nil {
		return err
	}
	if doc.Skipped {
		return t.q.DeleteVec(ctx, doc.ID)
	}
	if doc.Vector == nil {
		return nil
	}
	return t.q.PutVec(ctx, platformsqlite.PutVecParams{DocID: doc.ID, Embedding: vecBlob(doc.Vector)})
}

// vecDocChanged reports whether the row of doc changed since NextVecBatch read it. It fails
// with sql.ErrNoRows when the row is gone.
func (t *Tx) vecDocChanged(ctx context.Context, projectID uuid.UUID, doc *store.VecDoc) (bool, error) {
	if doc.ID < 0 {
		now, err := t.q.GetVecTrace(ctx, platformsqlite.GetVecTraceParams{TraceRowid: -doc.ID, ProjectID: projectID})
		return orEmpty(now.Name) != doc.Name || orEmpty(now.FirstError) != doc.Message, err
	}
	version, err := t.q.SpanVersion(ctx, doc.ID)
	return version != nil && *version != *doc.Version, err
}

// vecBlob encodes a vector as sqlite-vec reads it.
func vecBlob(vector []float32) []byte {
	blob := make([]byte, 0, 4*len(vector))
	for _, v := range vector {
		blob = binary.LittleEndian.AppendUint32(blob, math.Float32bits(v))
	}
	return blob
}
