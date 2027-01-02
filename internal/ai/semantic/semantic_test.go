package semantic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/aryanvijaywargia/continua/internal/ai"
	"github.com/aryanvijaywargia/continua/internal/ai/llm"
	"github.com/aryanvijaywargia/continua/internal/ai/llm/llmtest"
	"github.com/aryanvijaywargia/continua/internal/config"
	"github.com/aryanvijaywargia/continua/internal/store"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
	"github.com/aryanvijaywargia/continua/internal/testutil"
)

// world is a project in a new SQLite file, with the semantic search on and a fake server
// for the model.
type world struct {
	store   *sqlite.Store
	service *ai.Service
	server  *llmtest.EmbedServer
	vector  func(text string) []float32
	index   *Index
	project uuid.UUID
	trace   uuid.UUID
}

func newWorld(t *testing.T) *world {
	t.Helper()
	keyring.MockInit()
	llmtest.ClearKeyEnv(t)
	s, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	w := &world{
		store:   s,
		service: ai.NewService(s, &config.AIConfig{Enabled: true, CredentialsFile: filepath.Join(t.TempDir(), "credentials.json")}),
		vector:  func(text string) []float32 { return []float32{1, float32(len(text))} },
		project: testutil.CreateProject(t, s).ID,
	}
	w.server = llmtest.NewEmbedServer(t, func(text string) []float32 { return w.vector(text) })
	w.restart(t)
	w.trace = testutil.UpsertTrace(t, s, &store.UpsertTraceParams{ProjectID: w.project, TraceID: "t", Name: testutil.Ptr("checkout")}).ID
	w.update(t, &ai.EmbeddingUpdate{Enabled: testutil.Ptr(true), Provider: testutil.Ptr("ollama"), BaseURL: &w.server.URL, Model: testutil.Ptr("fake")})
	return w
}

// restart replaces the index, as a new server process does.
func (w *world) restart(t *testing.T) {
	t.Helper()
	w.index = New(w.store, w.service)
	t.Cleanup(w.index.Stop)
}

func (w *world) update(t *testing.T, u *ai.EmbeddingUpdate) {
	t.Helper()
	require.NoError(t, w.service.UpdateEmbedding(context.Background(), *u))
}

func (w *world) span(t *testing.T, name, output string) {
	t.Helper()
	text, err := json.Marshal(output)
	require.NoError(t, err)
	testutil.UpsertSpan(t, w.store, &store.UpsertSpanParams{
		ProjectID: w.project, TraceID: w.trace, SpanID: name, Name: name, Type: "llm", Status: "completed", Level: "default",
		StartTime: time.Now(), Output: text,
	})
}

func (w *world) query(t *testing.T, text string) float64 {
	t.Helper()
	_, coverage, err := w.index.Query(context.Background(), w.project, text)
	require.NoError(t, err)
	return coverage
}

func (w *world) vecIndex(t *testing.T) store.VecIndex {
	t.Helper()
	index, err := w.store.VecIndex(context.Background(), w.project, store.VecSpec{Model: "ollama/fake", Redacted: true})
	require.NoError(t, err)
	return index
}

// documents returns the texts that the server got, without those of queries.
func (w *world) documents(queries ...string) []string {
	return slices.DeleteFunc(w.server.Texts(), func(text string) bool { return slices.Contains(queries, text) })
}

// tokens returns what the test used. Midnight can come while it runs.
func (w *world) tokens(t *testing.T) (all int64) {
	t.Helper()
	yesterday := time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly)
	for _, day := range []string{yesterday, ai.Today()} {
		used, err := w.store.AITokensOn(context.Background(), day)
		require.NoError(t, err)
		all += used
	}
	return all
}

// A server that stops in the middle of a catch-up goes on after the last batch that it
// stored: each document goes to the model, and to the index, once.
func TestAStoppedCatchUpGoesOnWithoutGapsOrDuplicates(t *testing.T) {
	w := newWorld(t)
	want := make([]string, 1, 1+3*batchDocs)
	want[0] = "checkout"
	for i := range 3 * batchDocs {
		name := fmt.Sprintf("span-%03d", i)
		w.span(t, name, "x")
		want = append(want, name+"\n\"x\"")
	}
	slices.Reverse(want[1:]) // The newest span comes first.
	// The query and the first batch pass. The second batch blocks until the server stops.
	blocked := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	var requests int
	w.server.Answer(func(*llmtest.EmbedRequest) int {
		if requests++; requests == 3 {
			close(blocked)
			<-release
		}
		return http.StatusOK
	})
	coverage := w.query(t, "q")
	assert.InDelta(t, float64(batchDocs)/float64(len(want)), coverage, 1e-9, "the answer tells that the index is behind")
	<-blocked
	w.index.Stop()
	first := w.documents("q")[:batchDocs]
	assert.Equal(t, int64(1+batchDocs), w.tokens(t))

	w.server.Answer(nil)
	w.restart(t)
	before := len(w.documents("q"))
	assert.InDelta(t, 1, w.query(t, "q"), 0)
	assert.Equal(t, want, append(first, w.documents("q")[before:]...))
	assert.Equal(t, store.VecIndex{Docs: int64(len(want)), Coverage: 1, Stored: true}, w.vecIndex(t))
	assert.Equal(t, int64(len(want)+2), w.tokens(t), "the two queries and each document, once")
}

// Another model embeds every document again, and the same one only what changed. A span
// that was written again with the same text is not sent.
func TestANewModelRebuildsTheIndex(t *testing.T) {
	w := newWorld(t)
	w.span(t, "ask", "refund")
	w.query(t, "q")
	require.Equal(t, []string{"checkout", "ask\n\"refund\""}, w.documents("q"))

	w.query(t, "q")
	w.span(t, "ask", "other")
	w.span(t, "ask", "refund")
	w.query(t, "q")
	require.Len(t, w.documents("q"), 2)

	w.update(t, &ai.EmbeddingUpdate{Model: testutil.Ptr("fake-2")})
	assert.InDelta(t, 1, w.query(t, "q"), 0)
	assert.Equal(t, []string{"checkout", "ask\n\"refund\"", "checkout", "ask\n\"refund\""}, w.documents("q"))
	requests := w.server.Requests()
	assert.Equal(t, "fake-2", requests[len(requests)-1].Model)

	require.NoError(t, w.service.Update(context.Background(), w.project, ai.Update{Redact: testutil.Ptr(false)}))
	w.query(t, "q")
	assert.Len(t, w.documents("q"), 6, "the redaction setting changes the text of the documents")
}

// A long name is cut as the other parts are, after the redaction.
func TestDocumentTextCutsEachPart(t *testing.T) {
	const email = "ana@example.com"
	long := strings.Repeat("y", store.MaxVecText-8) + email + strings.Repeat("z", 60_000)
	text := documentText(&store.VecDoc{Name: long, Message: long, Input: long, Output: long}, true)
	assert.LessOrEqual(t, len(text), 4*store.MaxVecText+3)
	assert.NotContains(t, text, "ana@")
}

// Nothing goes to a remote host before the user agrees, and then no secret does. A key of
// the chat model does not go to the server of the embeddings.
func TestARemoteHostGetsRedactedTextAfterConsent(t *testing.T) {
	const email = "ana@example.com"
	w := newWorld(t)
	t.Setenv("CONTINUA_AI_API_KEY", "key-of-the-chat-model")
	// The output is cut in the middle of the address, so it must be redacted before the cut.
	w.span(t, "ask "+email, strings.Repeat("y", store.MaxVecText-8)+email)
	// 0.0.0.0 reaches this machine, and is not a loopback address.
	remote := strings.Replace(w.server.URL, "127.0.0.1", "0.0.0.0", 1)
	w.update(t, &ai.EmbeddingUpdate{Provider: testutil.Ptr("openai"), BaseURL: &remote, APIKey: testutil.Ptr("key-of-the-embeddings")})

	_, _, err := w.index.Query(context.Background(), w.project, "refund for "+email)
	var consent *ai.ConsentError
	require.ErrorAs(t, err, &consent)
	assert.Equal(t, "0.0.0.0", consent.Host)
	require.Empty(t, w.server.Requests())

	w.update(t, &ai.EmbeddingUpdate{ConsentHost: testutil.Ptr("0.0.0.0")})
	assert.InDelta(t, 1, w.query(t, "refund for "+email), 0)
	texts := w.server.Texts()
	require.Len(t, texts, 3)
	for _, text := range texts {
		assert.NotContains(t, text, "ana@")
	}
	assert.True(t, strings.HasPrefix(texts[0], "refund for "), texts[0])
	for _, request := range w.server.Requests() {
		assert.Equal(t, "Bearer key-of-the-embeddings", request.Authorization)
		assert.Equal(t, "/embeddings", request.Path)
	}
}

// The index stops before the request that goes over the daily cap, and goes on when the cap
// is higher.
func TestTheIndexStopsAtTheDailyCap(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.span(t, "ask", strings.Repeat("y", 400))
	require.NoError(t, w.service.Update(ctx, w.project, ai.Update{DailyTokenCap: testutil.Ptr(int64(50))}))
	assert.Less(t, w.query(t, "q"), 1.0)
	require.ErrorIs(t, w.index.LastError(w.project), ai.ErrDailyCap)
	assert.Equal(t, []string{"q"}, w.server.Texts())

	require.NoError(t, w.service.Update(ctx, w.project, ai.Update{DailyTokenCap: testutil.Ptr(int64(1))}))
	_, _, err := w.index.Query(ctx, w.project, "another query")
	require.ErrorIs(t, err, ai.ErrDailyCap)

	require.NoError(t, w.service.Update(ctx, w.project, ai.Update{DailyTokenCap: testutil.Ptr(int64(1000))}))
	assert.InDelta(t, 1, w.query(t, "q"), 0)
	assert.NoError(t, w.index.LastError(w.project))
}

// Clients that send the same new query at the same time share one request, and one that goes
// away does not end it. Another project and another setting get their own request.
func TestClientsShareTheRequestOfAQuery(t *testing.T) {
	w := newWorld(t)
	asked, release := make(chan struct{}, 10), make(chan struct{})
	w.server.Answer(func(*llmtest.EmbedRequest) int {
		asked <- struct{}{}
		<-release
		return http.StatusOK
	})
	errs := make(chan error, 11)
	query := func(ctx context.Context, project uuid.UUID, clients int) {
		embedder, err := w.service.Embedder(ctx, project)
		require.NoError(t, err)
		for range clients {
			go func() {
				_, err := w.index.queryVector(ctx, project, &embedder, "q")
				errs <- err
			}()
		}
	}
	ctx := context.Background()
	first, leave := context.WithCancel(ctx)
	query(first, w.project, 1)
	<-asked
	query(ctx, w.project, 8)
	leave()
	require.ErrorIs(t, <-errs, context.Canceled)

	query(ctx, testutil.CreateProject(t, w.store).ID, 1)
	<-asked
	require.NoError(t, w.service.Update(ctx, w.project, ai.Update{Redact: testutil.Ptr(false)}))
	query(ctx, w.project, 1)
	<-asked
	close(release)
	for range 10 {
		require.NoError(t, <-errs)
	}
	assert.Equal(t, []string{"q", "q", "q"}, w.server.Texts())
	assert.Equal(t, int64(3), w.tokens(t), "each request counts once")
}

// Equal queries share a request also when more queries run than the index keeps.
func TestManyQueriesShareTheirRequests(t *testing.T) {
	w := newWorld(t)
	const queries = 2 * maxCachedQueries
	asked, release := make(chan struct{}, 2*queries), make(chan struct{})
	w.server.Answer(func(*llmtest.EmbedRequest) int {
		asked <- struct{}{}
		<-release
		return http.StatusOK
	})
	embedder, err := w.service.Embedder(context.Background(), w.project)
	require.NoError(t, err)
	running := map[*queryVector]bool{}
	for range 2 {
		for i := range queries {
			key := queryKey{project: w.project, spec: embedder.Spec, baseURL: embedder.BaseURL, text: fmt.Sprint("q", i)}
			running[w.index.startQuery(key, &embedder)] = true
		}
	}
	for range queries {
		<-asked
	}
	close(release)
	require.Len(t, running, queries)
	for q := range running {
		<-q.done
		require.NoError(t, q.err)
	}
	w.index.Stop()
	assert.Len(t, w.server.Texts(), queries)
	assert.Empty(t, w.index.asking)
	assert.Len(t, w.index.queries, maxCachedQueries)
}

type panicEmbedder struct{}

func (panicEmbedder) Embed(context.Context, []string, bool) (llm.Embedding, error) { panic("a bug") }

// A panic for a query does not stop the server: the query fails, and the next one asks again.
func TestAPanicFailsOnlyTheQuery(t *testing.T) {
	w := newWorld(t)
	embedder, err := w.service.Embedder(context.Background(), w.project)
	require.NoError(t, err)
	embedder.Embedder = panicEmbedder{}
	_, err = w.index.queryVector(context.Background(), w.project, &embedder, "q")
	require.ErrorContains(t, err, "panicked")
	assert.InDelta(t, 1, w.query(t, "q"), 0)
}

// Clients that share a request share its error, and the next query asks again.
func TestAFailedQueryIsNotKept(t *testing.T) {
	w := newWorld(t)
	w.server.Answer(func(*llmtest.EmbedRequest) int { return http.StatusServiceUnavailable })
	_, _, err := w.index.Query(context.Background(), w.project, "q")
	require.ErrorIs(t, err, ai.ErrProvider)
	w.server.Answer(nil)
	assert.InDelta(t, 1, w.query(t, "q"), 0)
}

// Queries that run at the same time do not go over the daily cap together.
func TestParallelQueriesShareTheDailyCap(t *testing.T) {
	w := newWorld(t)
	require.NoError(t, w.service.Update(context.Background(), w.project, ai.Update{DailyTokenCap: testutil.Ptr(int64(3))}))
	release := make(chan struct{})
	w.server.Answer(func(*llmtest.EmbedRequest) int {
		<-release
		return http.StatusOK
	})
	const queries = 8
	errs := make(chan error, queries)
	for i := range queries {
		go func() {
			_, _, err := w.index.Query(context.Background(), w.project, fmt.Sprintf("q%d", i))
			errs <- err
		}()
	}
	for range queries - 3 {
		require.ErrorIs(t, <-errs, ai.ErrDailyCap)
	}
	close(release)
	for range 3 {
		require.NoError(t, <-errs)
	}
	assert.Equal(t, int64(3), w.tokens(t))
}

// models runs a function before each check of the daily cap.
type models struct {
	*ai.Service
	beforeCheck func()
}

func (m models) CheckEmbed(ctx context.Context, projectID uuid.UUID, e *ai.Embedder, tokens int64) error {
	m.beforeCheck()
	return m.Service.CheckEmbed(ctx, projectID, e, tokens)
}

// The daily cap counts a request once, also when the request ends while the index checks
// another one: its tokens are then either reserved or stored.
func TestARequestThatEndsDuringACheckCountsOnce(t *testing.T) {
	w := newWorld(t)
	require.NoError(t, w.service.Update(context.Background(), w.project, ai.Update{DailyTokenCap: testutil.Ptr(int64(2))}))
	arrived, release := make(chan struct{}, 2), make(chan struct{})
	w.server.Answer(func(*llmtest.EmbedRequest) int {
		arrived <- struct{}{}
		<-release
		return http.StatusOK
	})
	checks := 0
	index := New(w.store, models{w.service, func() {
		if checks++; checks != 2 {
			return
		}
		close(release)
		// Time for the first request to store its tokens, if the check does not stop that.
		for end := time.Now().Add(200 * time.Millisecond); w.tokens(t) == 0 && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
	}})
	t.Cleanup(index.Stop)
	embedder, err := w.service.Embedder(context.Background(), w.project)
	require.NoError(t, err)
	first := make(chan error, 1)
	go func() {
		_, err := index.queryVector(context.Background(), w.project, &embedder, "q1")
		first <- err
	}()
	<-arrived
	_, err = index.queryVector(context.Background(), w.project, &embedder, "q2")
	require.NoError(t, err)
	require.NoError(t, <-first)
	assert.Equal(t, int64(2), w.tokens(t))
}

// A document that the model refuses, or has no vector for, does not stop the index. The
// other documents of its batch get their vectors, and the model does not see it again until
// its text changes.
func TestARefusedDocumentIsSkipped(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity, http.StatusOK} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			w := newWorld(t)
			poison := func(text string) bool { return strings.Contains(text, "poison") }
			w.server.Answer(func(request *llmtest.EmbedRequest) int {
				if slices.ContainsFunc(request.Input, poison) {
					return status
				}
				return http.StatusOK
			})
			w.vector = func(text string) []float32 {
				if poison(text) {
					return []float32{0, 0}
				}
				return []float32{1, 1}
			}
			for i := range 20 {
				w.span(t, fmt.Sprintf("span-%02d", i), "x")
			}
			w.span(t, "poison-1", "x")
			w.span(t, "poison-2", "x")
			assert.InDelta(t, 1, w.query(t, "q"), 0)
			require.NoError(t, w.index.LastError(w.project))
			assert.Equal(t, store.VecIndex{Docs: 23, Skipped: 2, Coverage: 1, Stored: true}, w.vecIndex(t))
			found, err := w.store.SearchSpans(context.Background(), store.SpanSearch{
				Scope: store.BoundScope(w.project), Near: []float32{1, 1}, Limit: 50,
			})
			require.NoError(t, err)
			assert.Len(t, found, 20)

			before := len(w.server.Requests())
			w.span(t, "poison-1", "x")
			w.query(t, "q")
			assert.Len(t, w.server.Requests(), before)
			_, _, err = w.index.Query(context.Background(), w.project, "poison")
			require.ErrorIs(t, err, ai.ErrProvider)
		})
	}
}

// A document that is alone in its batch is skipped only when the model still takes another
// text. A server that refuses every text stops the pass with nothing skipped.
func TestARefusalOfEveryTextSkipsNothing(t *testing.T) {
	w := newWorld(t)
	w.query(t, "q")
	w.server.Answer(func(request *llmtest.EmbedRequest) int {
		if strings.Contains(request.Input[0], "poison") {
			return http.StatusBadRequest
		}
		return http.StatusOK
	})
	w.span(t, "poison", "x")
	assert.InDelta(t, 1, w.query(t, "q"), 0)
	assert.Equal(t, store.VecIndex{Docs: 2, Skipped: 1, Coverage: 1, Stored: true}, w.vecIndex(t))
	assert.Equal(t, []string{"checkout", "poison\n\"x\"", "test"}, w.documents("q"))
	assert.Equal(t, int64(3), w.tokens(t), "the query, the trace and the test text")

	w.server.Answer(func(*llmtest.EmbedRequest) int { return http.StatusBadRequest })
	for i := range batchDocs {
		w.span(t, fmt.Sprintf("span-%02d", i), "x")
	}
	before := len(w.server.Requests())
	assert.Less(t, w.query(t, "q"), 1.0)
	require.ErrorIs(t, w.index.LastError(w.project), ai.ErrProvider)
	assert.Equal(t, int64(1), w.vecIndex(t).Skipped)
	assert.Len(t, w.server.Requests(), before+8, "64 texts, the halves down to one text, and the test text")

	w.server.Answer(nil)
	assert.InDelta(t, 1, w.query(t, "q"), 0)
	assert.Equal(t, store.VecIndex{Docs: 2 + batchDocs, Skipped: 1, Coverage: 1, Stored: true}, w.vecIndex(t))
}

// The tokens of an answer that the index refuses count.
func TestTheTokensOfARefusedAnswerCount(t *testing.T) {
	w := newWorld(t)
	w.query(t, "q")
	require.Equal(t, int64(2), w.tokens(t), "the query and the trace")
	w.vector = func(string) []float32 { return []float32{1, 2, 3} }
	w.span(t, "ask", "x")
	w.query(t, "q")
	require.ErrorContains(t, w.index.LastError(w.project), "a vector of 3 numbers")
	assert.Equal(t, int64(3), w.tokens(t))
	w.vector = func(string) []float32 { return nil }
	_, _, err := w.index.Query(context.Background(), w.project, "another query")
	require.ErrorContains(t, err, "empty vector")
	assert.Equal(t, int64(4), w.tokens(t))
}

// After a Retry-After of the server, no request goes out before its time, also not for a
// query.
func TestTheIndexWaitsAsTheServerAsks(t *testing.T) {
	w := newWorld(t)
	w.server.RetryAfter("60")
	w.server.Answer(func(request *llmtest.EmbedRequest) int {
		if request.Input[0] != "q" {
			return http.StatusTooManyRequests
		}
		return http.StatusOK
	})
	w.query(t, "q")
	var apiErr *llm.APIError
	require.ErrorAs(t, w.index.LastError(w.project), &apiErr)
	assert.Equal(t, time.Minute, apiErr.RetryAfter)
	w.server.Answer(nil)
	_, _, err := w.index.Query(context.Background(), w.project, "another query")
	require.ErrorAs(t, err, &apiErr)
	assert.Greater(t, apiErr.RetryAfter, 50*time.Second)
	w.query(t, "q")
	assert.Len(t, w.server.Requests(), 2)
}

func TestRetryDelay(t *testing.T) {
	down := errors.New("the server is down")
	assert.Equal(t, 5*time.Minute, retryDelay(down, 1))
	assert.Equal(t, 10*time.Minute, retryDelay(down, 2))
	assert.Equal(t, time.Hour, retryDelay(down, 100))
	assert.Equal(t, 5*time.Minute, retryDelay(ai.ErrDailyCap, 100))
	assert.Equal(t, 20*time.Second, retryDelay(&llm.APIError{RetryAfter: 20 * time.Second}, 3))
	assert.Equal(t, time.Hour, retryDelay(&llm.APIError{RetryAfter: 24 * time.Hour}, 1))
}

// The message of a server can repeat the text of a document, so the log leaves it out.
func TestTheLogHasNoServerMessage(t *testing.T) {
	err := fmt.Errorf("%w: %w", ai.ErrProvider, &llm.APIError{StatusCode: 500, Message: "cannot read: card 4242"})
	assert.Equal(t, "the model provider failed with HTTP status 500", withoutMessage(err).Error())
	assert.Equal(t, ai.ErrDailyCap, withoutMessage(ai.ErrDailyCap))
}

// While ingest writes, the index leaves it most of the time.
func TestTheIndexRestsWhileIngestWrites(t *testing.T) {
	w := newWorld(t)
	for i := range 2 * batchDocs {
		w.span(t, fmt.Sprintf("before-%03d", i), "x")
	}
	var asked, answered []time.Time
	w.server.Answer(func(request *llmtest.EmbedRequest) int {
		if len(request.Input) == 1 {
			return http.StatusOK
		}
		asked = append(asked, time.Now())
		if len(asked) <= 2 {
			for i := range batchDocs {
				w.span(t, fmt.Sprintf("during-%d-%03d", len(asked), i), "x")
			}
		}
		answered = append(answered, time.Now())
		return http.StatusOK
	})
	w.query(t, "q")
	require.Eventually(t, func() bool { return w.query(t, "q") == 1 }, 20*time.Second, 10*time.Millisecond)
	w.index.Stop()
	require.Greater(t, len(asked), 2)
	assert.GreaterOrEqual(t, asked[2].Sub(answered[1]), restFactor*answered[1].Sub(asked[1]))
}

// The sweeper reads new spans after the first query, and ends when the user turns the
// search off.
func TestTheSweeperFollowsTheSetting(t *testing.T) {
	w := newWorld(t)
	assert.False(t, w.index.sweep(), "no query has used the index")
	w.query(t, "q")
	w.span(t, "late", "x")
	require.True(t, w.index.sweep())
	require.Eventually(t, func() bool { return len(w.documents("q")) == 2 }, 10*time.Second, time.Millisecond)

	w.update(t, &ai.EmbeddingUpdate{Enabled: testutil.Ptr(false)})
	w.span(t, "later", "x")
	assert.False(t, w.index.sweep())
	_, _, err := w.index.Query(context.Background(), w.project, "q")
	require.ErrorIs(t, err, ai.ErrSemanticOff)
	assert.Len(t, w.documents("q"), 2)
}

// A failed request leaves the index where it was, and the next query tries again.
func TestAFailedProviderLosesNothing(t *testing.T) {
	w := newWorld(t)
	w.server.Answer(func(request *llmtest.EmbedRequest) int {
		if request.Input[0] != "q" {
			return http.StatusServiceUnavailable
		}
		return http.StatusOK
	})
	assert.Zero(t, w.query(t, "q"))
	require.ErrorIs(t, w.index.LastError(w.project), ai.ErrProvider)
	require.True(t, w.index.sweep())
	w.index.Stop()
	assert.Len(t, w.documents("q"), 1, "the sweeper waits after an error")

	w.server.Answer(nil)
	w.restart(t)
	assert.InDelta(t, 1, w.query(t, "q"), 0)

	require.NoError(t, w.index.Delete(context.Background(), w.project))
	assert.False(t, w.vecIndex(t).Stored)
}
