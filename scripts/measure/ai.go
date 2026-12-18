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
	semantic bool
	catchUp  time.Duration
	// before and after are the idle server with the spans of the first ingest, before
	// and after the first AI request, so that the two differ only by AI.
	before, after idleResult
	// ingest is a second ingest with semantic search on, and queried a third one with a
	// semantic query each queryEvery, the worst case of #618.
	ingest, queried time.Duration
	spans           int
	queries         int64
	embedRequests   int64
	queryErrors     int64
	firstQueryError string
}

// measureAI measures the idle server with the spans of the first ingest, starts the AI
// service with the first AI request, turns the semantic search on and waits for its
// index to read every span, and measures the idle server again. Then it ingests with
// semantic search on, and again with a semantic query each queryEvery.
func measureAI(ctx context.Context, srv *server, db database, stub *embedServer, batches int) (*aiResult, error) {
	res := &aiResult{spans: batches * spansPerBatch}
	pid := srv.cmd.Process.Pid
	var err error
	if err := pause(ctx, gcSettle); err != nil {
		return nil, err
	}
	if res.before, err = measureIdle(ctx, pid, db, aiIdleWindow); err != nil {
		return nil, err
	}
	if res.semantic, res.catchUp, err = startAI(ctx, srv.baseURL, stub); err != nil {
		return nil, err
	}
	if err := pause(ctx, gcSettle); err != nil {
		return nil, err
	}
	if res.after, err = measureIdle(ctx, pid, db, aiIdleWindow); err != nil {
		return nil, err
	}
	if !res.semantic {
		return res, nil
	}
	if res.ingest, err = ingest(ctx, srv.baseURL, "measure-semantic", batches); err != nil {
		return nil, err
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
	res.queried, err = ingest(ctx, srv.baseURL, "measure-queried", batches)
	close(done)
	wg.Wait()
	res.embedRequests = stub.requests.Load()
	return res, err
}

// startAI sends the first AI request, and on SQLite turns semantic search on with the stub
// and waits until its index covers every span. It reports whether semantic search is on,
// and the time of the catch-up.
func startAI(ctx context.Context, baseURL string, stub *embedServer) (bool, time.Duration, error) {
	if err := call(ctx, baseURL, http.MethodGet, "/api/ai/settings", nil); err != nil {
		return false, 0, err
	}
	// The index reads up to 90,000 spans, more tokens than the default daily cap: 0
	// removes it. The stub costs nothing.
	if err := call(ctx, baseURL, http.MethodPut, "/api/ai/settings", map[string]any{"daily_token_cap": 0}); err != nil {
		return false, 0, err
	}
	err := call(ctx, baseURL, http.MethodPut, "/api/ai/semantic",
		map[string]any{"enabled": true, "provider": "openai", "base_url": stub.URL + "/v1", "model": "stub-embed"})
	var status *statusError
	switch {
	case errors.As(err, &status) && status.code == http.StatusNotImplemented:
		return false, 0, nil
	case err != nil:
		return false, 0, err
	}
	start := time.Now()
	if err := waitForIndex(ctx, baseURL); err != nil {
		return false, 0, err
	}
	return true, time.Since(start), nil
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
	fmt.Printf("| Idle RSS with %d spans, before the first AI request | %.1f MB |\n", r.spans, megabytes(r.before.rss))
	fmt.Printf("| Idle RSS with %d spans, after the first AI request%s | %.1f MB |\n", r.spans, r.label(), megabytes(r.after.rss))
	fmt.Printf("| Idle memory with %d spans, before the first AI request | %.1f MB |\n", r.spans, megabytes(r.before.memory))
	fmt.Printf("| Idle memory with %d spans, after the first AI request%s | %.1f MB |\n", r.spans, r.label(), megabytes(r.after.memory))
	fmt.Printf("| Idle CPU with %d spans, before the first AI request (%s) | %.2f %% of one core |\n", r.spans, aiIdleWindow, r.before.cpuPercent)
	fmt.Printf("| Idle CPU with %d spans, after the first AI request%s (%s) | %.2f %% of one core |\n", r.spans, r.sweeper(), aiIdleWindow, r.after.cpuPercent)
	fmt.Printf("| %s, before the first AI request | %s |\n", db.writesLabel(), r.before.writes)
	fmt.Printf("| %s, after the first AI request | %s |\n", db.writesLabel(), r.after.writes)
	if !r.semantic {
		fmt.Println("| Semantic search | n/a: the Postgres store has no semantic index |")
		return
	}
	fmt.Printf("| First catch-up of the semantic index (%d spans) | %.1f s |\n", r.spans, r.catchUp.Seconds())
	fmt.Printf("| Ingest %d more spans with semantic search on | %.2f s, %.0f spans/s |\n", r.spans, r.ingest.Seconds(), float64(r.spans)/r.ingest.Seconds())
	fmt.Printf("| Ingest %d more spans with semantic search on, a query each %s (%d queries, %d failed) | %.2f s, %.0f spans/s |\n",
		r.spans, queryEvery, r.queries, r.queryErrors, r.queried.Seconds(), float64(r.spans)/r.queried.Seconds())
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
	gateIdleMemory = 45 << 20
	gateSpansPerS  = 10_000
)

// idleMemory is the value of an idle memory row: the memory without the clean pages of
// files, which the mark is for, and the RSS, each with its change since before when
// before is not nil.
func idleMemory(idle idleResult, before *idleResult) string {
	if before == nil {
		return fmt.Sprintf("%.1f MB (RSS %.1f MB)", megabytes(idle.memory), megabytes(idle.rss))
	}
	return fmt.Sprintf("%.1f MB, %+.1f MB (RSS %.1f MB, %+.1f MB)", megabytes(idle.memory),
		megabytes(idle.memory-before.memory), megabytes(idle.rss), megabytes(idle.rss-before.rss))
}

// gate prints the resource rows of the AI release gate, and fails when one fails. Each
// "after" row compares with the idle server that holds the same spans before the first
// AI request. The idle SQL is on Postgres the transactions, which count each statement
// outside a transaction; on SQLite, which has no such count, the growth of the database
// files. The memory rows mark the memory without the clean pages of files, which the RSS
// of the same server counts or not from run to run (privateMemory).
func (r *aiResult) gate(empty idleResult, spansPerS float64) error {
	type row struct {
		name, value string
		// pass is nil for a record with no mark.
		pass *bool
	}
	mark := func(pass bool) *bool { return &pass }
	rows := []row{
		{"Idle memory, empty database, before the first AI request, at most 45 MB", idleMemory(empty, nil), mark(empty.memory <= gateIdleMemory)},
		{fmt.Sprintf("Idle memory with %d spans, before the first AI request", r.spans), idleMemory(r.before, nil), nil},
		{fmt.Sprintf("Idle memory with %d spans, after the first AI request, at most 45 MB", r.spans),
			idleMemory(r.after, &r.before), mark(r.after.memory <= gateIdleMemory)},
		{"No idle AI SQL: the idle count after the first AI request is not more than before it",
			fmt.Sprintf("%d before, %d after", r.before.delta, r.after.delta), mark(r.after.delta <= r.before.delta)},
		{"Ingest, at least 10,000 spans/s", fmt.Sprintf("%.0f spans/s", spansPerS), mark(spansPerS >= gateSpansPerS)},
	}
	if r.semantic {
		rate, queried := float64(r.spans)/r.ingest.Seconds(), float64(r.spans)/r.queried.Seconds()
		rows = append(rows,
			row{"Ingest with semantic search on, at least 10,000 spans/s", fmt.Sprintf("%.0f spans/s", rate), mark(rate >= gateSpansPerS)},
			row{"Ingest with semantic search on and a semantic query each 100 ms: no query fails, the speed is a record",
				fmt.Sprintf("%.0f spans/s, %d of %d queries failed", queried, r.queryErrors, r.queries), mark(r.queryErrors == 0)})
	}
	rows = append(rows, row{"Idle CPU after the first AI request" + r.sweeper(), fmt.Sprintf("%.2f %% of one core", r.after.cpuPercent), nil})
	fmt.Printf("\n| AI release gate | Value | Result |\n|---|---|---|\n")
	failed, marked := 0, 0
	for _, row := range rows {
		result := "record"
		if row.pass != nil {
			marked++
			result = "PASS"
			if !*row.pass {
				result, failed = "FAIL", failed+1
			}
		}
		fmt.Printf("| %s | %s | %s |\n", row.name, row.value, result)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d resource rows of the AI release gate failed", failed, marked)
	}
	return nil
}
