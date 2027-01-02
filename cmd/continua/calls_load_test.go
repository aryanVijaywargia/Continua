package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/api"
)

const (
	loadAgents        = 100
	loadRuns          = 3
	loadSpansPerBatch = 50
	loadSpansPerSec   = 5000
)

var sqliteBusy = regexp.MustCompile(`SQLITE_BUSY|database is locked`)

// loadModes are the ways in which the agents of TestCallLoad make their calls, with the
// limits of #455 in milliseconds. The added p99 is the p99 during the ingest minus the
// p99 of the same calls without it. A limit of 0 is no limit.
var loadModes = []struct {
	name               string
	run                func(l *callLoad) []float64
	addedP99, p50, p99 float64
}{
	{name: "steady, 100 agents at 1 call/s", run: (*callLoad).steady, addedP99: 20},
	{name: "burst of 10", run: func(l *callLoad) []float64 { return l.bursts(10, 100, 100*time.Millisecond) }, addedP99: 20},
	{name: "burst of 100", run: func(l *callLoad) []float64 { return l.bursts(100, 20, 500*time.Millisecond) }, p50: 100, p99: 250},
}

// TestCallLoad measures what the journal adds to a tool call, begin and complete over
// HTTP, while a server ingests 5,000 spans/s. Its limits hold for an idle machine, so it
// runs only with CONTINUA_LOAD_TEST=1:
//
//	CONTINUA_LOAD_TEST=1 go test ./cmd/continua -run TestCallLoad -v -timeout 20m
func TestCallLoad(t *testing.T) {
	if os.Getenv("CONTINUA_LOAD_TEST") != "1" {
		t.Skip("set CONTINUA_LOAD_TEST=1")
	}
	setSQLiteServeTestEnv(t)
	server, url := startServerProcess(t)
	l := newCallLoad(t, url)
	l.burst(loadAgents) // Warm up.

	for run := 1; run <= loadRuns; run++ {
		for _, mode := range loadModes {
			alone := mode.run(l)
			ctx, stop := context.WithCancel(context.Background())
			ingest := l.startIngest(ctx)
			during := mode.run(l)
			stop()
			ingest.wait()

			added := percentile(during, 99) - percentile(alone, 99)
			name := fmt.Sprintf("run %d, %s", run, mode.name)
			t.Logf("%s: alone p50 %.1f p99 %.1f ms; during the ingest p50 %.1f p99 %.1f max %.1f ms (%d calls); added p99 %.1f ms; ingest %.0f spans/s, batch p50 %.1f p99 %.1f ms",
				name, percentile(alone, 50), percentile(alone, 99), percentile(during, 50), percentile(during, 99), slices.Max(during),
				len(during), added, ingest.spansPerSecond(), percentile(ingest.batches, 50), percentile(ingest.batches, 99))
			if mode.addedP99 > 0 {
				assert.LessOrEqual(t, added, mode.addedP99, "added p99, %s", name)
			}
			if mode.p50 > 0 {
				assert.LessOrEqual(t, percentile(during, 50), mode.p50, "p50, %s", name)
				assert.LessOrEqual(t, percentile(during, 99), mode.p99, "p99, %s", name)
			}
			assert.GreaterOrEqual(t, ingest.spansPerSecond(), 0.95*loadSpansPerSec, "the server must keep up with the ingest, %s", name)
		}
	}
	assert.Zero(t, l.errors.Load(), "requests that failed")
	server.kill()
	assert.Empty(t, sqliteBusy.FindAllString(server.stderr.String(), -1))
}

// TestLongRunLoad measures that a write in a long run is not slower than one in a new run.
// The limit holds for an idle machine, so it runs only with CONTINUA_LOAD_TEST=1:
//
//	CONTINUA_LOAD_TEST=1 go test ./cmd/continua -run TestLongRunLoad -v
func TestLongRunLoad(t *testing.T) {
	if os.Getenv("CONTINUA_LOAD_TEST") != "1" {
		t.Skip("set CONTINUA_LOAD_TEST=1")
	}
	setSQLiteServeTestEnv(t)
	_, url := startServerProcess(t)
	l := newCallLoad(t, url)

	const parts, callsPerPart = 5, 1000
	medians := make([]float64, 0, parts)
	for part := range parts {
		latencies := make([]float64, callsPerPart)
		for i := range latencies {
			latencies[i] = l.call(0)
		}
		medians = append(medians, percentile(latencies, 50))
		t.Logf("steps %d to %d of the run: p50 %.2f p99 %.2f ms",
			part*callsPerPart, (part+1)*callsPerPart, medians[part], percentile(latencies, 99))
	}
	assert.Zero(t, l.errors.Load(), "requests that failed")
	assert.LessOrEqual(t, medians[parts-1], 1.5*medians[0], "a call in a long run")
}

// callLoad is the agents of TestCallLoad, each with a run and an attached executor.
type callLoad struct {
	t      *testing.T
	url    string
	client *http.Client
	runs   []string
	calls  atomic.Int64
	errors atomic.Int64
}

func newCallLoad(t *testing.T, url string) *callLoad {
	t.Helper()
	l := &callLoad{
		t: t, url: url,
		client: &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 256}, Timeout: time.Minute},
	}
	for i := range loadAgents {
		var run api.Run
		require.Equal(t, http.StatusOK,
			engineRequest(t, http.MethodPost, url+"/v1/runs", `{"origin":"gateway","name":"agent"}`, &run))
		l.runs = append(l.runs, run.Id.String())
		id := fmt.Sprintf("shim-%d", i)
		requireRegistered(t, url, id)
		attached, err := http.Get(url + "/v1/executors/" + id + "/attach")
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, attached.StatusCode)
		t.Cleanup(func() { _ = attached.Body.Close() })
	}
	return l
}

// steady makes each agent send about one call per second for 10 seconds, and returns the
// latencies in milliseconds.
func (l *callLoad) steady() []float64 {
	latencies := make([][]float64, loadAgents)
	var wg sync.WaitGroup
	deadline := time.Now().Add(10 * time.Second)
	for i := range loadAgents {
		wg.Go(func() {
			time.Sleep(time.Duration(i) * time.Second / loadAgents)
			for time.Now().Before(deadline) {
				latencies[i] = append(latencies[i], l.call(i))
				time.Sleep(time.Second)
			}
		})
	}
	wg.Wait()
	return slices.Concat(latencies...)
}

// bursts sends size calls at the same moment, times over.
func (l *callLoad) bursts(size, times int, gap time.Duration) []float64 {
	latencies := make([]float64, 0, size*times)
	for range times {
		latencies = append(latencies, l.burst(size)...)
		time.Sleep(gap)
	}
	return latencies
}

func (l *callLoad) burst(size int) []float64 {
	latencies := make([]float64, size)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range size {
		wg.Go(func() {
			<-start
			latencies[i] = l.call(i)
		})
	}
	close(start)
	wg.Wait()
	return latencies
}

// call journals one tool call of an agent, and returns how long that took.
func (l *callLoad) call(agent int) float64 {
	n := l.calls.Add(1)
	calls := l.url + "/v1/runs/" + l.runs[agent] + "/calls"
	start := time.Now()
	var begun api.CallBeginResponse
	ok := l.post(calls+":begin", fmt.Appendf(nil, `{"client_call_id":"c%[1]d","executor_id":"shim-%[2]d","pass_id":"p%[2]d",
		"occurrence":1,"kind":"mcp","server":"load","tool":"write","args":{"n":%[1]d}}`, n, agent), &begun)
	if ok && begun.Action != api.CallActionExecute {
		l.t.Errorf("call %d got %s", n, begun.Action)
	}
	if ok {
		l.post(fmt.Sprintf("%s/%d:complete", calls, begun.Seq),
			fmt.Appendf(nil, `{"client_call_id":"c%d","result":{"content":[{"type":"text","text":"ok"}]}}`, n), nil)
	}
	return milliseconds(time.Since(start))
}

// post reports whether the server answered 200, and counts an error if not.
func (l *callLoad) post(url string, body []byte, out any) bool {
	resp, err := l.client.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		l.errors.Add(1)
		l.t.Logf("%s: %v", url, err)
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		l.errors.Add(1)
		l.t.Logf("%s: %d %.200s %v", url, resp.StatusCode, answer, err)
		return false
	}
	if out != nil {
		if err := json.Unmarshal(answer, out); err != nil {
			l.errors.Add(1)
			l.t.Logf("%s: %v", url, err)
			return false
		}
	}
	return true
}

// ingestLoad posts batches of spans until its context ends.
type ingestLoad struct {
	started time.Time
	elapsed time.Duration
	wg      sync.WaitGroup
	mu      sync.Mutex
	// batches are the latencies of the batches that the server took.
	batches []float64
}

// startIngest sends loadSpansPerSec spans per second, with up to 16 posts at a time. A
// batch that would be the 17th is not sent, and shows in the rate.
func (l *callLoad) startIngest(ctx context.Context) *ingestLoad {
	in := &ingestLoad{started: time.Now()}
	slots := make(chan struct{}, 16)
	in.wg.Go(func() {
		ticker := time.NewTicker(time.Second * loadSpansPerBatch / loadSpansPerSec)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			select {
			case slots <- struct{}{}:
			default:
				continue
			}
			in.wg.Go(func() {
				defer func() { <-slots }()
				body := ingestLoadBatch()
				start := time.Now()
				if l.post(l.url+"/v1/ingest", body, nil) {
					in.mu.Lock()
					in.batches = append(in.batches, milliseconds(time.Since(start)))
					in.mu.Unlock()
				}
			})
		}
	})
	return in
}

func (in *ingestLoad) wait() {
	in.wg.Wait()
	in.elapsed = time.Since(in.started)
}

func (in *ingestLoad) spansPerSecond() float64 {
	return float64(len(in.batches)*loadSpansPerBatch) / in.elapsed.Seconds()
}

var ingestLoadTraces atomic.Int64

// ingestLoadBatch is one trace with loadSpansPerBatch spans of about 1 KB.
func ingestLoadBatch() []byte {
	trace := fmt.Sprintf("load-%d", ingestLoadTraces.Add(1))
	text := strings.Repeat("x", 500)
	var body bytes.Buffer
	fmt.Fprintf(&body, `{"batch_key":%[1]q,"traces":[{"trace_id":%[1]q,"name":"load","status":"completed"}],"spans":[`, trace)
	now := time.Now().UTC()
	for i := range loadSpansPerBatch {
		if i > 0 {
			body.WriteByte(',')
		}
		at := now.Add(time.Duration(i) * time.Millisecond)
		fmt.Fprintf(&body, `{"trace_id":%q,"span_id":"s%d","name":"step","type":"tool","status":"completed","start_time":%q,"end_time":%q,"input":{"prompt":%[5]q},"output":{"text":%[5]q}}`,
			trace, i, at.Format(time.RFC3339Nano), at.Add(time.Millisecond).Format(time.RFC3339Nano), text)
	}
	body.WriteString("]}")
	return body.Bytes()
}

func milliseconds(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

func percentile(values []float64, p int) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Sorted(slices.Values(values))
	return sorted[min(len(sorted)-1, len(sorted)*p/100)]
}
