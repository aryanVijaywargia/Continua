//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// aiIdleWindow is the idle window of MEASURE_AI=1: the gate asks for a minute (#625).
	aiIdleWindow = 60 * time.Second
	// aiIngestBatches makes the ingest of MEASURE_AI=1 long enough for the index to catch
	// up while it runs: 30,000 spans, as in the measurement of #618.
	aiIngestBatches = 1500
	// queryEvery is how often a semantic query starts a catch-up while the second ingest
	// runs, the worst case of #618.
	queryEvery = 100 * time.Millisecond
	// gcSettle is the wait before the idle window after the first AI request. The ingest
	// and the catch-up before it grow the heap, and an idle Go server gives memory back
	// only after a GC: the runtime forces one every 2 minutes, and then returns the free
	// pages. Without the wait the row would measure the ingest, not AI.
	gcSettle = 2*time.Minute + 15*time.Second
	// embedDimensions is the size of the stub's vectors.
	embedDimensions = 256
)

// embedServer is an OpenAI-compatible embedding server on this machine that answers at
// once, so the measurement holds the cost of Continua and not of a model. The server
// under measurement uses it as its chat and its embedding model, with a key that is not
// a real one: it never reads the keychain.
type embedServer struct {
	*httptest.Server
	requests atomic.Int64
}

func newEmbedServer() *embedServer {
	s := &embedServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(s.embed))
	return s
}

func (s *embedServer) env() []string {
	return []string{
		"CONTINUA_AI_PREVIEW=1", "CONTINUA_AI_DISABLED=", "CONTINUA_AI_PROVIDER=openai",
		"CONTINUA_AI_BASE_URL=" + s.URL + "/v1", "CONTINUA_AI_MODEL=stub", "CONTINUA_AI_FAST_MODEL=",
		"CONTINUA_AI_API_KEY=not-a-real-key", "OPENAI_API_KEY=not-a-real-key",
	}
}

// embed answers POST /v1/embeddings with a vector of each input that its text decides.
func (s *embedServer) embed(w http.ResponseWriter, r *http.Request) {
	s.requests.Add(1)
	var req struct {
		Input []string `json:"input"`
	}
	if r.URL.Path != "/v1/embeddings" || json.NewDecoder(r.Body).Decode(&req) != nil {
		http.Error(w, `{"error":{"message":"not an embedding request"}}`, http.StatusNotFound)
		return
	}
	type item struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	}
	answer := struct {
		Data  []item         `json:"data"`
		Usage map[string]int `json:"usage"`
	}{Usage: map[string]int{"prompt_tokens": 0}}
	for i, text := range req.Input {
		sum := sha256.Sum256([]byte(text))
		vector := make([]float32, embedDimensions)
		for j := range vector {
			vector[j] = float32(binary.BigEndian.Uint16(sum[(2*j)%len(sum):])%1000+1) / 1000
		}
		answer.Data = append(answer.Data, item{Index: i, Embedding: vector})
		answer.Usage["prompt_tokens"] += len(text) / 4
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(answer)
}

// aiResult is what MEASURE_AI=1 adds to the report.
type aiResult struct {
	// semantic is false on Postgres, which has no semantic index.
	semantic        bool
	catchUp         time.Duration
	idle            idleResult
	ingest          time.Duration
	spans           int
	queries         int64
	embedRequests   int64
	queryErrors     int64
	firstQueryError string
}

// measureAI starts the AI service with the first AI request, turns the semantic search on
// and waits for its index to read every span, measures the idle server again, and ingests
// again while a semantic query runs every queryEvery.
func measureAI(ctx context.Context, srv *server, db database, stub *embedServer, batches int) (*aiResult, error) {
	res := &aiResult{spans: batches * spansPerBatch}
	if err := call(ctx, srv.baseURL, http.MethodGet, "/api/ai/settings", nil); err != nil {
		return nil, err
	}
	err := call(ctx, srv.baseURL, http.MethodPut, "/api/ai/semantic",
		map[string]any{"enabled": true, "provider": "openai", "base_url": stub.URL + "/v1", "model": "stub-embed"})
	var status *statusError
	switch {
	case errors.As(err, &status) && status.code == http.StatusNotImplemented:
	case err != nil:
		return nil, err
	default:
		res.semantic = true
		start := time.Now()
		if err := waitForIndex(ctx, srv.baseURL); err != nil {
			return nil, err
		}
		res.catchUp = time.Since(start)
	}

	if err := pause(ctx, gcSettle); err != nil {
		return nil, err
	}
	if res.idle, err = measureIdle(ctx, srv.cmd.Process.Pid, db, aiIdleWindow); err != nil {
		return nil, err
	}
	if !res.semantic {
		return res, nil
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for tick := time.NewTicker(queryEvery); ; {
			select {
			case <-done:
				tick.Stop()
				return
			case <-tick.C:
				res.queries++
				if err := semanticQuery(ctx, srv.baseURL); err != nil {
					res.queryErrors++
					if res.firstQueryError == "" {
						res.firstQueryError = err.Error()
					}
				}
			}
		}
	}()
	res.ingest, err = ingest(ctx, srv.baseURL, "measure-semantic", batches)
	close(done)
	wg.Wait()
	res.embedRequests = stub.requests.Load()
	return res, err
}

// waitForIndex starts the index with a semantic query and waits until it covers every
// span and trace of the project.
func waitForIndex(ctx context.Context, baseURL string) error {
	if err := semanticQuery(ctx, baseURL); err != nil {
		return err
	}
	for deadline := time.Now().Add(10 * time.Minute); time.Now().Before(deadline); {
		var settings struct {
			Index struct {
				Coverage float64 `json:"coverage"`
				Error    string  `json:"error"`
			} `json:"index"`
		}
		resp, err := client.Get(baseURL + "/api/ai/semantic")
		if err != nil {
			return err
		}
		err = json.NewDecoder(resp.Body).Decode(&settings)
		_ = resp.Body.Close()
		switch {
		case err != nil:
			return fmt.Errorf("read the semantic index: %w", err)
		case settings.Index.Error != "":
			return fmt.Errorf("the semantic index stopped: %s", settings.Index.Error)
		case settings.Index.Coverage >= 1:
			return nil
		}
		if err := pause(ctx, 500*time.Millisecond); err != nil {
			return err
		}
	}
	return errors.New("the semantic index did not catch up in 10 minutes")
}

func semanticQuery(ctx context.Context, baseURL string) error {
	return call(ctx, baseURL, http.MethodPost, "/api/spans/search", map[string]any{"query": "step", "mode": "semantic", "limit": 5})
}

// statusError is an answer of the server with a status over 299.
type statusError struct {
	code int
	body string
}

func (e *statusError) Error() string { return fmt.Sprintf("status %d: %s", e.code, e.body) }

// call sends a request with a JSON body, when body is not nil, and drops the answer.
func call(ctx context.Context, baseURL, method, path string, body any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("%s %s: %w", method, path, &statusError{code: resp.StatusCode, body: string(msg)})
	}
	return nil
}

func (r *aiResult) print(db database) {
	fmt.Printf("| Idle RSS after the first AI request%s | %.1f MB |\n", r.label(), megabytes(r.idle.rss))
	fmt.Printf("| Idle CPU after the first AI request%s (%s) | %.2f %% of one core |\n", r.sweeper(), aiIdleWindow, r.idle.cpuPercent)
	fmt.Printf("| %s, after the first AI request | %s |\n", db.writesLabel(), r.idle.writes)
	if !r.semantic {
		fmt.Println("| Semantic search | n/a: the Postgres store has no semantic index |")
		return
	}
	fmt.Printf("| First catch-up of the semantic index | %.1f s |\n", r.catchUp.Seconds())
	fmt.Printf("| Ingest %d spans with semantic search on, a query each %s (%d queries, %d failed) | %.2f s, %.0f spans/s |\n",
		r.spans, queryEvery, r.queries, r.queryErrors, r.ingest.Seconds(), float64(r.spans)/r.ingest.Seconds())
	fmt.Printf("| Requests to the embedding stub | %d |\n", r.embedRequests)
	if r.firstQueryError != "" {
		fmt.Printf("\nFirst failed query: %s\n", r.firstQueryError)
	}
}

// sweeper names the semantic sweeper, which runs every 30 s once semantic search is on,
// in the idle CPU row.
func (r *aiResult) sweeper() string {
	if r.semantic {
		return ", the semantic sweeper on"
	}
	return ""
}

func (r *aiResult) label() string {
	if r.semantic {
		return ", semantic index on"
	}
	return ""
}

// The resource marks of the AI release gate (#625).
const (
	gateIdleRSS   = 45 << 20
	gateSpansPerS = 10_000
)

// gate prints the resource rows of the AI release gate, and fails when one fails. The
// idle SQL of AI is the change from the idle window before the first AI request: on
// Postgres the transactions, which count each statement outside a transaction; on
// SQLite, which has no such count, the growth of the database files.
func (r *aiResult) gate(before idleResult, spansPerS float64) error {
	type row struct {
		name, value string
		pass        bool
	}
	rows := []row{
		{"Idle RSS before the first AI request, at most 45 MB", fmt.Sprintf("%.1f MB", megabytes(before.rss)), before.rss <= gateIdleRSS},
		{"Idle RSS after the first AI request, at most 45 MB", fmt.Sprintf("%.1f MB", megabytes(r.idle.rss)), r.idle.rss <= gateIdleRSS},
		{"No idle AI SQL: the idle count after the first AI request is not more than before it",
			fmt.Sprintf("%d before, %d after", before.delta, r.idle.delta), r.idle.delta <= before.delta},
		{"Ingest, at least 10,000 spans/s", fmt.Sprintf("%.0f spans/s", spansPerS), spansPerS >= gateSpansPerS},
	}
	if r.semantic {
		rate := float64(r.spans) / r.ingest.Seconds()
		rows = append(rows, row{"Ingest with semantic search on, at least 10,000 spans/s", fmt.Sprintf("%.0f spans/s", rate), rate >= gateSpansPerS && r.queryErrors == 0})
	}
	rows = append(rows, row{"Idle CPU after the first AI request" + r.sweeper() + ", a record with no mark",
		fmt.Sprintf("%.2f %% of one core", r.idle.cpuPercent), true})
	fmt.Printf("\n| AI release gate | Value | Result |\n|---|---|---|\n")
	failed := 0
	for _, row := range rows {
		result := "PASS"
		if !row.pass {
			result, failed = "FAIL", failed+1
		}
		fmt.Printf("| %s | %s | %s |\n", row.name, row.value, result)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d resource rows of the AI release gate failed", failed, len(rows))
	}
	return nil
}
