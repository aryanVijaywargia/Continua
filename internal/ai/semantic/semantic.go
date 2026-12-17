// Package semantic keeps the vector index of the semantic search and embeds its queries.
//
// Nothing runs before the first semantic query of a project. Each query starts a pass that
// brings the project's index up to date, and waits for it for a short time. After that, the
// index looks for new spans of the project twice a minute, until the user turns the search
// off.
package semantic

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/ai"
	"github.com/continua-ai/continua/internal/ai/llm"
	"github.com/continua-ai/continua/internal/ai/redact"
	"github.com/continua-ai/continua/internal/store"
)

const (
	// batchDocs is the most documents of one request to the model, and so of one write
	// transaction, which takes about 10 ms.
	batchDocs = 64
	// batchTimeout leaves a local model the time to load and to read a whole batch.
	batchTimeout = 5 * time.Minute
	// queryTimeout bounds the request for the vector of a query.
	queryTimeout = 10 * time.Second
	// queryBudget is how long a query waits for the index.
	queryBudget = 2 * time.Second
	// sweepEvery is how often the index looks for new spans.
	sweepEvery = 30 * time.Second
	// retryAfter is how long the index waits after a pass that failed.
	retryAfter = 5 * time.Minute
	// maxCachedQueries is how many query vectors the index keeps. The next page of a search
	// needs the same vector.
	maxCachedQueries = 32
)

// Models gives out the embedding model. *ai.Service implements it.
type Models interface {
	Embedder(ctx context.Context, projectID uuid.UUID) (ai.Embedder, error)
	CheckEmbed(ctx context.Context, projectID uuid.UUID, e *ai.Embedder, tokens int64) error
}

// Index keeps the vector indexes of the projects that semantic queries read.
type Index struct {
	store  store.VecStore
	models Models

	// ctx ends when the index stops; wg counts the goroutines.
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu sync.Mutex
	// projects holds each project that had a semantic query, until its settings change.
	projects map[uuid.UUID]*project
	passes   map[passKey]*pass
	queries  []queryVector
	sweeping bool
}

// project is what the index keeps of a project between two passes.
type project struct {
	embedder ai.Embedder
	// err is the error of the last pass, and retryAt when the sweeper tries again.
	err     error
	retryAt time.Time
}

type passKey struct {
	project uuid.UUID
	spec    store.VecSpec
}

// pass is a running catch-up of one index. done closes when it ends.
type pass struct {
	started time.Time
	done    chan struct{}
}

type queryVector struct {
	spec   store.VecSpec
	text   string
	vector []float32
}

// New returns an index over s that does nothing until the first Query.
func New(s store.VecStore, models Models) *Index {
	ctx, cancel := context.WithCancel(context.Background())
	return &Index{
		store: s, models: models, ctx: ctx, cancel: cancel,
		projects: map[uuid.UUID]*project{}, passes: map[passKey]*pass{},
	}
}

// Stop ends the passes and the sweeper, and waits for them. None starts after it.
func (x *Index) Stop() {
	x.mu.Lock()
	x.cancel()
	x.mu.Unlock()
	x.wg.Wait()
}

// Query returns the vector of text, for a search of the project's index, and the part of
// the project's spans and traces that the index has read, from 0 to 1. It first waits for a
// pass to read the new ones, until the pass is queryBudget old.
func (x *Index) Query(ctx context.Context, projectID uuid.UUID, text string) (vector []float32, coverage float64, err error) {
	embedder, err := x.models.Embedder(ctx, projectID)
	if err != nil {
		return nil, 0, err
	}
	if embedder.Spec.Redacted {
		text = redact.New().Redact(text)
	}
	vector, err = x.queryVector(ctx, projectID, &embedder, text)
	if err != nil {
		return nil, 0, err
	}
	if err := x.store.PrepareVecIndex(ctx, projectID, embedder.Spec, len(vector)); err != nil {
		return nil, 0, fmt.Errorf("prepare the vector index: %w", err)
	}

	x.mu.Lock()
	x.projects[projectID] = &project{embedder: embedder}
	running := x.startPass(projectID, &embedder)
	x.startSweeper()
	x.mu.Unlock()
	budget := time.NewTimer(time.Until(running.started.Add(queryBudget)))
	defer budget.Stop()
	select {
	case <-running.done:
	case <-budget.C:
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}

	index, err := x.store.VecIndex(ctx, projectID, embedder.Spec)
	return vector, index.Coverage, err
}

func (x *Index) queryVector(ctx context.Context, projectID uuid.UUID, e *ai.Embedder, text string) ([]float32, error) {
	x.mu.Lock()
	for i := range x.queries {
		if q := &x.queries[i]; q.spec == e.Spec && q.text == text {
			x.mu.Unlock()
			return q.vector, nil
		}
	}
	x.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	vectors, usage, err := x.embed(ctx, projectID, e, []string{text}, true)
	if err != nil {
		return nil, err
	}
	if err := x.store.AddAIUsage(ctx, usage); err != nil {
		return nil, fmt.Errorf("store the token usage: %w", err)
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.queries = append(x.queries, queryVector{spec: e.Spec, text: text, vector: vectors[0]})
	if len(x.queries) > maxCachedQueries {
		x.queries = x.queries[1:]
	}
	return vectors[0], nil
}

// embed checks that the settings allow a request for texts, and sends it.
func (x *Index) embed(
	ctx context.Context, projectID uuid.UUID, e *ai.Embedder, texts []string, query bool,
) ([][]float32, *store.AIUsage, error) {
	size := 0
	for _, text := range texts {
		size += len(text)
	}
	if err := x.models.CheckEmbed(ctx, projectID, e, llm.EmbedTokens(int64(size))); err != nil {
		return nil, nil, err
	}
	embedding, err := e.Embed(ctx, texts, query)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ai.ErrProvider, err)
	}
	return embedding.Vectors, &store.AIUsage{
		Day: ai.Today(), Provider: e.ProviderName, Model: e.Name, InputTokens: int64(embedding.Tokens),
	}, nil
}

// LastError returns the error that stopped the last pass of the project, or nil.
func (x *Index) LastError(projectID uuid.UUID) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if p := x.projects[projectID]; p != nil {
		return p.err
	}
	return nil
}

// Delete deletes the project's index. The next semantic query starts a new one.
func (x *Index) Delete(ctx context.Context, projectID uuid.UUID) error {
	x.mu.Lock()
	delete(x.projects, projectID)
	x.mu.Unlock()
	return x.store.DeleteVecIndex(ctx, projectID)
}

// startPass returns the running pass of the project's index, or starts one. The caller
// holds x.mu.
func (x *Index) startPass(projectID uuid.UUID, e *ai.Embedder) *pass {
	key := passKey{projectID, e.Spec}
	if running := x.passes[key]; running != nil {
		return running
	}
	started := &pass{started: time.Now(), done: make(chan struct{})}
	if x.ctx.Err() != nil {
		close(started.done)
		return started
	}
	x.passes[key] = started
	x.wg.Go(func() {
		err := x.catchUp(projectID, e)
		x.mu.Lock()
		defer x.mu.Unlock()
		delete(x.passes, key)
		close(started.done)
		if p := x.projects[projectID]; p != nil && p.embedder.Spec == e.Spec {
			p.err = err
			p.retryAt = time.Time{}
			if err != nil {
				p.retryAt = time.Now().Add(retryAfter)
			}
		}
		if err != nil && x.ctx.Err() == nil {
			slog.Warn("the semantic index stopped", "project_id", projectID, "err", err)
		}
	})
	return started
}

// catchUp embeds what the project's index has not read yet. It ends early when the index is
// gone or has another spec.
func (x *Index) catchUp(projectID uuid.UUID, e *ai.Embedder) error {
	for {
		batch, err := x.store.NextVecBatch(x.ctx, projectID, e.Spec, batchDocs)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the next documents: %w", err)
		}
		usage, err := x.embedBatch(projectID, e, &batch)
		if err != nil {
			return err
		}
		// The provider counts the tokens now, so a stop of the server does not lose them.
		if _, err := x.store.SaveVecBatch(context.WithoutCancel(x.ctx), &batch, usage); err != nil {
			return err
		}
		if batch.Done {
			return nil
		}
	}
}

// embedBatch sets the hash of each document in batch, and the vector of each one whose text
// changed. The usage is nil when none did.
func (x *Index) embedBatch(projectID uuid.UUID, e *ai.Embedder, batch *store.VecBatch) (*store.AIUsage, error) {
	var texts []string
	var changed []*store.VecDoc
	for i := range batch.Docs {
		doc := &batch.Docs[i]
		text := documentText(doc, e.Spec.Redacted)
		sum := sha256.Sum256([]byte(text))
		if hash := hex.EncodeToString(sum[:]); hash != doc.Hash {
			doc.Hash = hash
			texts = append(texts, text)
			changed = append(changed, doc)
		}
	}
	if len(texts) == 0 {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(x.ctx, batchTimeout)
	defer cancel()
	vectors, usage, err := x.embed(ctx, projectID, e, texts, false)
	if err != nil {
		return nil, err
	}
	if len(vectors[0]) != batch.Dim {
		return nil, fmt.Errorf("%w: the model answered a vector of %d numbers, and the index has %d: search again",
			ai.ErrProvider, len(vectors[0]), batch.Dim)
	}
	for i, doc := range changed {
		doc.Vector = vectors[i]
	}
	return usage, nil
}

// documentText returns the text of doc that the model gets. It redacts each part before it
// cuts it: a part of a secret matches no rule.
func documentText(doc *store.VecDoc, redacted bool) string {
	clean := func(text string) string { return text }
	if redacted {
		clean = redact.New().Redact
	}
	parts := []string{clean(doc.Name)}
	for _, part := range []string{doc.Message, doc.Input, doc.Output} {
		if part == "" {
			continue
		}
		part = clean(part)
		if len(part) > store.MaxVecText {
			part = strings.ToValidUTF8(part[:store.MaxVecText], "")
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "\n")
}

// startSweeper starts the goroutine that keeps the indexes up to date, unless it runs. The
// caller holds x.mu.
func (x *Index) startSweeper() {
	if x.sweeping || x.ctx.Err() != nil {
		return
	}
	x.sweeping = true
	x.wg.Go(func() {
		ticker := time.NewTicker(sweepEvery)
		defer ticker.Stop()
		for {
			select {
			case <-x.ctx.Done():
				return
			case <-ticker.C:
				if !x.sweep() {
					return
				}
			}
		}
	})
}

// sweep starts a pass for each project, and forgets the projects whose settings changed. It
// reports false, and the sweeper ends, when none is left.
func (x *Index) sweep() bool {
	x.mu.Lock()
	embedders := map[uuid.UUID]ai.Embedder{}
	for id, p := range x.projects {
		embedders[id] = p.embedder
	}
	x.mu.Unlock()
	for id, embedder := range embedders {
		err := x.models.CheckEmbed(x.ctx, id, &embedder, 0)
		x.mu.Lock()
		switch p := x.projects[id]; {
		case p == nil || p.embedder.Spec != embedder.Spec:
		case err != nil && !errors.Is(err, ai.ErrDailyCap):
			delete(x.projects, id)
		case err == nil && time.Now().After(p.retryAt):
			x.startPass(id, &embedder)
		}
		x.mu.Unlock()
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.sweeping = len(x.projects) > 0
	return x.sweeping
}
