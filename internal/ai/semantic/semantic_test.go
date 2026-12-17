package semantic

import (
	"context"
	"encoding/json"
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

	"github.com/continua-ai/continua/internal/ai"
	"github.com/continua-ai/continua/internal/ai/llm/llmtest"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/sqlite"
	"github.com/continua-ai/continua/internal/testutil"
)

// world is a project in a new SQLite file, with the semantic search on and a fake server
// for the model.
type world struct {
	store   *sqlite.Store
	service *ai.Service
	server  *llmtest.EmbedServer
	index   *Index
	project uuid.UUID
	trace   uuid.UUID
}

func newWorld(t *testing.T) *world {
	t.Helper()
	keyring.MockInit()
	for _, name := range []string{"CONTINUA_AI_API_KEY", "OPENAI_API_KEY"} {
		t.Setenv(name, "")
	}
	s, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "continua.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	w := &world{
		store:   s,
		service: ai.NewService(s, &config.AIConfig{Enabled: true, CredentialsFile: filepath.Join(t.TempDir(), "credentials.json")}),
		server:  llmtest.NewEmbedServer(t, func(text string) []float32 { return []float32{1, float32(len(text))} }),
		project: testutil.CreateProject(t, s).ID,
	}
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

// documents returns the texts that the server got, without those of queries.
func (w *world) documents(queries ...string) []string {
	return slices.DeleteFunc(w.server.Texts(), func(text string) bool { return slices.Contains(queries, text) })
}

func (w *world) tokens(t *testing.T) int64 {
	t.Helper()
	used, err := w.store.AITokensOn(context.Background(), ai.Today())
	require.NoError(t, err)
	return used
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
	index, err := w.store.VecIndex(context.Background(), w.project, store.VecSpec{Model: "ollama/fake", Redacted: true})
	require.NoError(t, err)
	assert.Equal(t, store.VecIndex{Docs: int64(len(want)), Coverage: 1}, index)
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
	index, err := w.store.VecIndex(context.Background(), w.project, store.VecSpec{Model: "ollama/fake", Redacted: true})
	require.NoError(t, err)
	assert.Zero(t, index.Docs)
}
