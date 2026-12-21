package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// VecStore holds the vector index of the semantic search (internal/ai/semantic). The
// SQLite store implements it; the Postgres store does not, because Postgres has no vector
// search without an extension.
//
// TraceFilter.Near and SpanSearch.Near search the index.
type VecStore interface {
	// PrepareVecIndex makes the project's index one of spec with vectors of dim numbers. An
	// index of another spec or dim, or the rest of a deleted one, goes first. It fails with
	// ErrNotFound when the project is gone.
	PrepareVecIndex(ctx context.Context, projectID uuid.UUID, spec VecSpec, dim int) error
	// VecIndex returns the state of the project's index of spec. Without one, it is the
	// state of an index that has read nothing.
	VecIndex(ctx context.Context, projectID uuid.UUID, spec VecSpec) (VecIndex, error)
	// NextVecBatch reads the next documents that the index has to embed: at most limit, and
	// the newest first. A span that runs waits until it has an end time or another status, or
	// until nothing wrote to it for VecQuietTime. It fails with ErrNotFound when the project has no index of spec.
	NextVecBatch(ctx context.Context, projectID uuid.UUID, spec VecSpec, limit int) (VecBatch, error)
	// SaveVecBatch stores the documents of batch and moves the index past them, in one write
	// transaction. It stores nothing, and returns false, when the index changed after
	// NextVecBatch read the batch.
	SaveVecBatch(ctx context.Context, batch *VecBatch) (saved bool, err error)
	// DeleteVecIndex deletes the project's index, of any spec. A new index that another call
	// prepares meanwhile stays.
	DeleteVecIndex(ctx context.Context, projectID uuid.UUID) error
	// AddAIUsage adds usage to its day.
	AddAIUsage(ctx context.Context, usage *AIUsage) error
}

// ErrNoVecStore reports a semantic search on a store that is not a VecStore.
var ErrNoVecStore = errors.New("semantic search is not supported on this store: it needs the default SQLite store")

// MaxVecText is the most bytes of each part of a document: the name, the message, the input
// and the output.
const MaxVecText = 2048

// VecQuietTime is how long a running span gets no write before the index embeds it as it
// is: its producer can have crashed, and then the span never ends.
const VecQuietTime = 10 * time.Minute

// VecSpec is what makes the vectors of an index comparable.
type VecSpec struct {
	// Model names the embedding model with its provider.
	Model string
	// Redacted reports that the text of the documents was redacted.
	Redacted bool
}

// VecIndex is the state of a project's vector index.
type VecIndex struct {
	// Docs is the number of documents that the index has read, and Skipped of those that the model refused.
	Docs, Skipped int64
	// Coverage is the part of the project's spans and traces that the index has read, from 0
	// to 1. Those that get no document count too.
	Coverage float64
	// RemainingDocs and RemainingBytes estimate the documents that the index still has to
	// embed, and their text, from the project's newest traces.
	RemainingDocs  int64
	RemainingBytes int64
	// Stored reports that the project has an index of any spec.
	Stored bool
}

// VecBatch is a step of the index: the documents to embed, and where the index is after
// them. Before SaveVecBatch, set Hash of each document, and Vector or Skipped.
type VecBatch struct {
	ProjectID uuid.UUID
	// Dim is the dimension of the vectors of the index.
	Dim  int
	Docs []VecDoc
	// Removed are the ids of the documents whose span or trace no longer gets one.
	Removed []int64
	// Waiting are the rowids of new spans that still run. The index comes back to them.
	Waiting []int64
	// Spans and Traces are where the index is after the batch, and RowsRead is how many
	// spans and traces of the project the batch read.
	Spans, Traces VecCursor
	RowsRead      int64
	// Generation is the state of the index that the batch read.
	Generation int64
	// Done reports that nothing is left after the batch.
	Done bool
	// LastSpan is the rowid of the newest span of all projects. It grows while spans come in.
	LastSpan int64
}

// VecCursor is what an index has read of a table: every rowid up to Through, except those of
// its gap, which are above GapFrom and up to GapTo.
type VecCursor struct {
	Through, GapFrom, GapTo int64
}

// VecDoc is the text of a span or a trace, as it is stored, and its vector.
type VecDoc struct {
	// ID is the rowid of the span, or the negated rowid of the trace.
	ID         int64
	TraceRowID int64
	// Version is the version of the span; nil for a trace.
	Version *int64
	Name    string
	// Message is the status message of the span, or that of the trace's first failed span.
	Message       string
	Input, Output string
	// Hash is the hash of the text that the index holds a vector of; empty for a new one.
	Hash string
	// Vector is the new vector; nil keeps the stored one.
	Vector []float32
	// Skipped reports that the model refused the text, so the document has no vector.
	Skipped bool
}
