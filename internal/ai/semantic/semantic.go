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
	"math"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/ai"
	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/ai/redact"
	"github.com/aryanvijaywargia/continua/internal/store"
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
	// retryAfter is how long the sweeper waits after a pass that failed. The time doubles with
	// each failure in a row, up to maxRetryAfter.
	retryAfter    = 5 * time.Minute
	maxRetryAfter = time.Hour
	// restFactor is how long a pass rests after a batch while ingest writes, in times of the
	// batch. Without it, a catch-up with a fast model took 20 % of the ingest rate.
	restFactor = 3
	// testText is a text that every model takes.
	testText = "test"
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

	// capMu makes one step of a check of the daily cap, and one of the end of a request, which
	// moves its tokens from reserved to the store. So a check counts each request once.
	capMu sync.Mutex
	// reserved is the estimate of the tokens of the requests that run.
	reserved int64

	mu sync.Mutex
	// projects holds each project that had a semantic query, until its settings change.
	projects map[uuid.UUID]*project
	passes   map[passKey]*pass
	// asking holds the requests for a query vector that run, and queries the last vectors.
	asking   map[queryKey]*queryVector
	queries  []*queryVector
	sweeping bool
	// waits holds, for each base URL, the time until which the server asked to wait.
	waits map[string]time.Time
}

// project is what the index keeps of a project between two passes.
type project struct {
	embedder ai.Embedder
	// err is the error of the last pass, failures how many passes failed in a row, and
	// retryAt when the sweeper tries again.
	err      error
	failures int
	retryAt  time.Time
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

// queryKey is what a query vector is of. It is never of another project or another setup of
// the model.
type queryKey struct {
	project uuid.UUID
	spec    store.VecSpec
	baseURL string
	text    string
}

// queryVector is the vector of a query, or the request for it until done closes, which sets
// vector or err.
type queryVector struct {
	key    queryKey
	done   chan struct{}
	vector []float32
	err    error
}

// New returns an index over s that does nothing until the first Query.
func New(s store.VecStore, models Models) *Index {
	ctx, cancel := context.WithCancel(context.Background())
	return &Index{
		store: s, models: models, ctx: ctx, cancel: cancel,
		projects: map[uuid.UUID]*project{}, asking: map[queryKey]*queryVector{}, passes: map[passKey]*pass{}, waits: map[string]time.Time{},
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
	p := x.projects[projectID]
	if p == nil || p.embedder.Spec != embedder.Spec || p.embedder.BaseURL != embedder.BaseURL {
		p = &project{}
		x.projects[projectID] = p
	}
	p.embedder = embedder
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

// queryVector returns the vector of a query. Callers that need the same one at the same time
// share one request, which goes on when a caller goes away.
func (x *Index) queryVector(ctx context.Context, projectID uuid.UUID, e *ai.Embedder, text string) ([]float32, error) {
	q := x.startQuery(queryKey{project: projectID, spec: e.Spec, baseURL: e.BaseURL, text: text}, e)
	select {
	case <-q.done:
		return q.vector, q.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// startQuery returns the stored vector or the running request of key, or starts a request.
func (x *Index) startQuery(key queryKey, e *ai.Embedder) *queryVector {
	x.mu.Lock()
	defer x.mu.Unlock()
	if running := x.asking[key]; running != nil {
		return running
	}
	if i := slices.IndexFunc(x.queries, func(q *queryVector) bool { return q.key == key }); i >= 0 {
		return x.queries[i]
	}
	q := &queryVector{key: key, done: make(chan struct{})}
	if q.err = x.ctx.Err(); q.err != nil {
		close(q.done)
		return q
	}
	x.asking[key] = q
	x.wg.Go(func() {
		vector, err := x.embedQuery(key, e)
		x.mu.Lock()
		defer x.mu.Unlock()
		q.vector, q.err = vector, err
		close(q.done)
		delete(x.asking, key)
		if err != nil {
			return
		}
		x.queries = append(x.queries, q)
		if len(x.queries) > maxCachedQueries {
			x.queries = x.queries[1:]
		}
	})
	return q
}

// embedQuery asks the model for the vector of key. It runs in a goroutine of the index, where
// a panic would stop the server, so it returns one as an error.
func (x *Index) embedQuery(key queryKey, e *ai.Embedder) (vector []float32, err error) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("the embedder panicked", "project_id", key.project, "panic", p, "stack", string(debug.Stack()))
			err = errors.New("the embedder panicked")
		}
	}()
	ctx, cancel := context.WithTimeout(x.ctx, queryTimeout)
	defer cancel()
	vectors, err := x.embed(ctx, key.project, e, []string{key.text}, true)
	if err != nil {
		return nil, err
	}
	if vectors[0] == nil {
		return nil, fmt.Errorf("%w: the model has no vector for the query", ai.ErrProvider)
	}
	return vectors[0], nil
}

// embed checks that the settings and the server allow a request for texts, sends it, and
// stores its tokens.
func (x *Index) embed(
	ctx context.Context, projectID uuid.UUID, e *ai.Embedder, texts []string, query bool,
) (vectors [][]float32, err error) {
	x.mu.Lock()
	wait := time.Until(x.waits[e.BaseURL])
	x.mu.Unlock()
	if wait > 0 {
		return nil, fmt.Errorf("%w: %w", ai.ErrProvider, &llm.APIError{
			StatusCode: http.StatusTooManyRequests, Message: "the server asked to wait", RetryAfter: wait,
		})
	}
	size := 0
	for _, text := range texts {
		size += len(text)
	}
	tokens := llm.EmbedTokens(int64(size))
	if err := x.reserve(ctx, projectID, e, tokens); err != nil {
		return nil, err
	}
	var embedding llm.Embedding
	defer func() {
		// The provider counts the tokens now, so a stop of the server does not lose them.
		if storeErr := x.settle(context.WithoutCancel(ctx), e, tokens, int64(embedding.Tokens)); storeErr != nil {
			vectors, err = nil, storeErr
		}
	}()

	embedding, err = e.Embed(ctx, texts, query)
	if err != nil {
		if wait := apiError(err).RetryAfter; wait > 0 {
			x.mu.Lock()
			x.waits[e.BaseURL] = time.Now().Add(min(wait, maxRetryAfter))
			x.mu.Unlock()
		}
		return nil, fmt.Errorf("%w: %w", ai.ErrProvider, err)
	}
	return embedding.Vectors, nil
}

// reserve checks that the settings and the daily cap allow a request of about tokens tokens,
// and reserves them until settle.
func (x *Index) reserve(ctx context.Context, projectID uuid.UUID, e *ai.Embedder, tokens int64) error {
	x.capMu.Lock()
	defer x.capMu.Unlock()
	if err := x.models.CheckEmbed(ctx, projectID, e, x.reserved+tokens); err != nil {
		return err
	}
	x.reserved += tokens
	return nil
}

// settle ends a request that reserved tokens, and stores the tokens that it used.
func (x *Index) settle(ctx context.Context, e *ai.Embedder, reserved, used int64) error {
	x.capMu.Lock()
	defer x.capMu.Unlock()
	x.reserved -= reserved
	if used <= 0 {
		return nil
	}
	usage := store.AIUsage{Day: ai.Today(), Provider: e.ProviderName, Model: e.Name, InputTokens: used}
	if err := x.store.AddAIUsage(ctx, &usage); err != nil {
		return fmt.Errorf("store the token usage: %w", err)
	}
	return nil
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
			if err == nil {
				p.failures, p.retryAt = 0, time.Time{}
			} else {
				p.failures++
				p.retryAt = time.Now().Add(retryDelay(err, p.failures))
			}
		}
		if err != nil && x.ctx.Err() == nil {
			slog.Warn("the semantic index stopped", "project_id", projectID, "err", withoutMessage(err))
		}
	})
	return started
}

// retryDelay returns how long the sweeper waits after the last of failures passes, which
// failed with err. The daily cap costs no request, so its wait stays short.
func retryDelay(err error, failures int) time.Duration {
	if wait := apiError(err).RetryAfter; wait > 0 {
		return min(wait, maxRetryAfter)
	}
	if errors.Is(err, ai.ErrDailyCap) {
		return retryAfter
	}
	return min(retryAfter<<min(failures-1, 4), maxRetryAfter)
}

// withoutMessage returns err for the log. The message of a server can repeat the text of a
// document, so only its status stays.
func withoutMessage(err error) error {
	if status := apiError(err).StatusCode; status != 0 {
		return fmt.Errorf("%w with HTTP status %d", ai.ErrProvider, status)
	}
	return err
}

// apiError returns the answer of the server in err, or the zero value when it has none.
func apiError(err error) llm.APIError {
	var apiErr *llm.APIError
	if errors.As(err, &apiErr) {
		return *apiErr
	}
	return llm.APIError{}
}

// catchUp embeds what the project's index has not read yet. It ends early when the index is
// gone or has another spec. While ingest writes as fast as the index reads, it rests after
// each batch.
func (x *Index) catchUp(projectID uuid.UUID, e *ai.Embedder) error {
	for lastSpan := int64(math.MaxInt64); ; {
		began := time.Now()
		batch, err := x.store.NextVecBatch(x.ctx, projectID, e.Spec, batchDocs)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the next documents: %w", err)
		}
		if err := x.embedBatch(projectID, e, &batch); err != nil {
			return err
		}
		// The model answered, so a stop of the server does not lose the vectors.
		if _, err := x.store.SaveVecBatch(context.WithoutCancel(x.ctx), &batch); err != nil {
			return err
		}
		if batch.Done {
			return nil
		}
		if batch.LastSpan-lastSpan >= batchDocs {
			select {
			case <-time.After(restFactor * time.Since(began)):
			case <-x.ctx.Done():
				return x.ctx.Err()
			}
		}
		lastSpan = batch.LastSpan
	}
}

// embedBatch sets the hash of each document in batch, and embeds each one whose text changed.
func (x *Index) embedBatch(projectID uuid.UUID, e *ai.Embedder, batch *store.VecBatch) error {
	var texts []string
	var changed []*store.VecDoc
	for i := range batch.Docs {
		doc := &batch.Docs[i]
		text := documentText(doc, e.Spec.Redacted)
		sum := sha256.Sum256([]byte(text))
		if hash := hex.EncodeToString(sum[:]); hash != doc.Hash {
			doc.Hash, doc.Skipped = hash, false
			texts = append(texts, text)
			changed = append(changed, doc)
		}
	}
	if len(texts) == 0 {
		return nil
	}
	return x.embedDocs(projectID, e, changed, texts, batch.Dim, new(bool))
}

// embedDocs sets the vector of each document. When the model refuses the request, it sends
// each half of it alone, so it skips only the documents that the model refuses alone.
// accepts reports that the model took a text of the batch. Until then, a refusal can be one
// of every text, so embedDocs sends testText before it skips a document.
func (x *Index) embedDocs(
	projectID uuid.UUID, e *ai.Embedder, docs []*store.VecDoc, texts []string, dim int, accepts *bool,
) error {
	ctx, cancel := context.WithTimeout(x.ctx, batchTimeout)
	defer cancel()
	vectors, err := x.embed(ctx, projectID, e, texts, false)
	if refused(err) {
		if len(docs) == 1 {
			if !*accepts {
				if _, err := x.embed(ctx, projectID, e, []string{testText}, false); err != nil {
					return err
				}
				*accepts = true
			}
			docs[0].Skipped = true
			return nil
		}
		half := len(docs) / 2
		if err := x.embedDocs(projectID, e, docs[:half], texts[:half], dim, accepts); err != nil {
			return err
		}
		return x.embedDocs(projectID, e, docs[half:], texts[half:], dim, accepts)
	}
	if err != nil {
		return err
	}
	*accepts = true
	for i, vector := range vectors {
		if vector != nil && len(vector) != dim {
			return fmt.Errorf("%w: the model answered a vector of %d numbers, and the index has %d: search again",
				ai.ErrProvider, len(vector), dim)
		}
		docs[i].Vector, docs[i].Skipped = vector, vector == nil
	}
	return nil
}

// refused reports that the model refuses the texts of a request: one is too long or not
// valid, or there are too many.
func refused(err error) bool {
	switch apiError(err).StatusCode {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

// documentText returns the text of doc that the model gets. It redacts each part before it
// cuts it: a part of a secret matches no rule.
func documentText(doc *store.VecDoc, redacted bool) string {
	clean := func(text string) string { return text }
	if redacted {
		clean = redact.New().Redact
	}
	var parts []string
	for _, part := range []string{doc.Name, doc.Message, doc.Input, doc.Output} {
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
