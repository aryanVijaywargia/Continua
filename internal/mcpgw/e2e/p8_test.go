package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/continua-ai/continua/internal/journal"
)

const (
	p8Agents        = 100
	p8BurstRounds   = 20
	p8BurstGap      = 500 * time.Millisecond
	p8SteadyFor     = 10 * time.Second
	p8SpansPerBatch = 50
	p8SpansPerSec   = 5000
)

// P8. 100 parallel calls during an ingest of 5,000 spans/s through /v1/ingest, with and
// without F_FULLFSYNC at each commit. A call's journal cost is calls:begin plus
// calls:complete: the latency the gateway adds to each tool call.
func TestP8Load(t *testing.T) {
	if os.Getenv("CONTINUA_E2E_P8") != "1" {
		t.Skip("set CONTINUA_E2E_P8=1")
	}
	for _, tc := range []struct{ fullfsync, group bool }{{false, false}, {false, true}, {true, false}, {true, true}} {
		fullfsync := tc.fullfsync
		t.Run(fmt.Sprintf("fullfsync_%v_group_commit_%v", tc.fullfsync, tc.group), func(t *testing.T) {
			var serverEnv []string
			if fullfsync {
				serverEnv = append(serverEnv, "CONTINUA_SQLITE_FULLFSYNC=1")
			}
			if tc.group {
				serverEnv = append(serverEnv, "CONTINUA_JOURNAL_GROUP_COMMIT=1")
			}
			e := newEnv(t, serverEnv...)
			e.putPolicy(journal.Policy{})
			l := &loader{e: e, http: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 256}, Timeout: 60 * time.Second}}
			for i := range p8Agents {
				l.runs = append(l.runs, e.createRun(journal.CreateRunRequest{Name: fmt.Sprintf("p8-%d", i)}))
			}
			l.burst() // warm up

			for _, mode := range []string{"burst", "steady"} {
				idle := l.measure(mode)
				ctx, stop := context.WithCancel(context.Background())
				ing := startIngest(ctx, e.url, l.http)
				loaded := l.measure(mode)
				stop()
				spans, elapsed, ingErrs := ing.wait()
				result(t, "fullfsync=%v group=%v %s: idle p50 %.2f ms p99 %.2f ms (%d calls); during ingest p50 %.2f ms p99 %.2f ms (%d calls, %d errors); added p50 %.2f ms p99 %.2f ms; ingest %.0f spans/s (target %d, %d errors)",
					fullfsync, tc.group, mode, pct(idle, 50), pct(idle, 99), len(idle), pct(loaded, 50), pct(loaded, 99), len(loaded),
					l.errors.Load(), pct(loaded, 50)-pct(idle, 50), pct(loaded, 99)-pct(idle, 99),
					float64(spans)/elapsed.Seconds(), p8SpansPerSec, ingErrs)
			}
			result(t, "fullfsync=%v group=%v: SQLITE_BUSY in server log %d; journal call errors %d",
				fullfsync, tc.group, strings.Count(e.serverLogs(), "SQLITE_BUSY"), l.errors.Load())
		})
	}
}

type loader struct {
	e      *env
	http   *http.Client
	runs   []string
	seq    atomic.Int64
	errors atomic.Int64
}

// measure returns the latencies of one mode: burst sends 100 calls at once, 20 times;
// steady runs 100 agents that each call about once a second.
func (l *loader) measure(mode string) []float64 {
	if mode == "burst" {
		var all []float64
		for range p8BurstRounds {
			all = append(all, l.burst()...)
			time.Sleep(p8BurstGap)
		}
		return all
	}
	var mu sync.Mutex
	var all []float64
	var wg sync.WaitGroup
	deadline := time.Now().Add(p8SteadyFor)
	for i := range p8Agents {
		wg.Add(1)
		go func() {
			defer wg.Done()
			time.Sleep(time.Duration(i) * 10 * time.Millisecond)
			for time.Now().Before(deadline) {
				ms := l.call(l.runs[i])
				mu.Lock()
				all = append(all, ms)
				mu.Unlock()
				time.Sleep(time.Second)
			}
		}()
	}
	wg.Wait()
	return all
}

// burst releases one call per agent at the same moment.
func (l *loader) burst() []float64 {
	out := make([]float64, p8Agents)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range p8Agents {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			out[i] = l.call(l.runs[i])
		}()
	}
	close(start)
	wg.Wait()
	return out
}

// call journals one tool call (begin, then complete) and returns its latency in ms.
func (l *loader) call(runID string) float64 {
	n := l.seq.Add(1)
	start := time.Now()
	var begin journal.BeginResponse
	err := l.post("/v1/runs/"+runID+"/calls:begin", journal.BeginRequest{
		ClientCallID: fmt.Sprintf("p8-%d", n), ExecutorID: "p8", Server: "load", Tool: "write",
		Args: json.RawMessage(fmt.Sprintf(`{"n":%d}`, n)), Occurrence: 1,
	}, &begin)
	if err == nil {
		err = l.post(fmt.Sprintf("/v1/runs/%s/calls/%d:complete", runID, begin.Seq), journal.CompleteRequest{
			ClientCallID: fmt.Sprintf("p8-%d", n), Result: json.RawMessage(`{"content":[{"type":"text","text":"ok"}]}`),
		}, nil)
	}
	if err != nil {
		l.errors.Add(1)
		l.e.t.Logf("journal call: %v", err)
	}
	return float64(time.Since(start).Microseconds()) / 1000
}

func (l *loader) post(path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	resp, err := l.http.Post(l.e.url+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %d %s", path, resp.StatusCode, data)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

type ingest struct {
	done   chan struct{}
	start  time.Time
	end    time.Time
	spans  atomic.Int64
	errors atomic.Int64
}

// startIngest posts batches of p8SpansPerBatch spans to /v1/ingest at p8SpansPerSec,
// with up to 16 posts in flight, until ctx ends.
func startIngest(ctx context.Context, url string, client *http.Client) *ingest {
	ing := &ingest{done: make(chan struct{}), start: time.Now()}
	sem := make(chan struct{}, 16)
	interval := time.Second * p8SpansPerBatch / p8SpansPerSec
	go func() {
		defer close(ing.done)
		var wg sync.WaitGroup
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for i := 0; ; i++ {
			select {
			case <-ctx.Done():
				wg.Wait()
				ing.end = time.Now()
				return
			case <-ticker.C:
			}
			select {
			case sem <- struct{}{}:
			default:
				continue // the server is behind: this batch is not sent
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				body, _ := json.Marshal(ingestBatch(i))
				resp, err := client.Post(url+"/v1/ingest", "application/json", bytes.NewReader(body))
				if err != nil {
					ing.errors.Add(1)
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					ing.errors.Add(1)
					return
				}
				ing.spans.Add(p8SpansPerBatch)
			}()
		}
	}()
	return ing
}

func (ing *ingest) wait() (spans int64, elapsed time.Duration, errors int64) {
	<-ing.done
	return ing.spans.Load(), ing.end.Sub(ing.start), ing.errors.Load()
}

// ingestBatch is one trace with p8SpansPerBatch spans of about 1 KB, as make measure.
func ingestBatch(i int) map[string]any {
	traceID := fmt.Sprintf("p8-%d-%d", time.Now().UnixNano(), i)
	t0 := time.Now().UTC()
	at := func(ms int) string { return t0.Add(time.Duration(ms) * time.Millisecond).Format(time.RFC3339Nano) }
	blob := strings.Repeat("x", 500)
	spans := make([]map[string]any, 0, p8SpansPerBatch)
	for j := range p8SpansPerBatch {
		span := map[string]any{
			"trace_id": traceID, "span_id": fmt.Sprintf("s%d", j), "name": fmt.Sprintf("step-%d", j),
			"type": "tool", "status": "completed", "start_time": at(j), "end_time": at(j + 1),
			"input": map[string]any{"prompt": blob}, "output": map[string]any{"text": blob}, "sequence": j,
		}
		if j > 0 {
			span["parent_span_id"] = "s0"
		}
		spans = append(spans, span)
	}
	return map[string]any{
		"batch_key": traceID,
		"traces":    []map[string]any{{"trace_id": traceID, "name": "p8", "status": "completed", "start_time": at(0), "end_time": at(p8SpansPerBatch)}},
		"spans":     spans,
	}
}

func pct(ms []float64, p int) float64 {
	if len(ms) == 0 {
		return 0
	}
	s := slices.Clone(ms)
	slices.Sort(s)
	return s[min(len(s)-1, len(s)*p/100)]
}
