package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// child is one lfspike process started by the bench.
type child struct {
	name    string
	cmd     *exec.Cmd
	started time.Time
	mu      sync.Mutex
	events  []map[string]any
	notify  chan struct{}
	done    chan struct{}
	state   *os.ProcessState
}

func startChild(outDir, name string, args ...string) (*child, error) {
	cmd := exec.Command(os.Args[0], args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	logFile, err := os.Create(filepath.Join(outDir, name+".log"))
	if err != nil {
		return nil, err
	}
	cmd.Stderr = logFile
	c := &child{name: name, cmd: cmd, notify: make(chan struct{}, 1), done: make(chan struct{})}
	c.started = time.Now()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 1<<20), 64<<20)
		for scanner.Scan() {
			line := scanner.Bytes()
			_, _ = logFile.Write(append(slices.Clone(line), '\n'))
			var ev map[string]any
			if json.Unmarshal(line, &ev) == nil {
				c.mu.Lock()
				c.events = append(c.events, ev)
				c.mu.Unlock()
				select {
				case c.notify <- struct{}{}:
				default:
				}
			}
		}
		_ = cmd.Wait()
		c.state = cmd.ProcessState
		_ = logFile.Close()
		close(c.done)
	}()
	return c, nil
}

func (c *child) find(event string) map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ev := range c.events {
		if ev["event"] == event {
			return ev
		}
	}
	return nil
}

func (c *child) waitEvent(event string, timeout time.Duration) (map[string]any, error) {
	deadline := time.After(timeout)
	for {
		if ev := c.find(event); ev != nil {
			return ev, nil
		}
		select {
		case <-c.notify:
		case <-c.done:
			if ev := c.find(event); ev != nil {
				return ev, nil
			}
			return nil, fmt.Errorf("%s exited before %s", c.name, event)
		case <-deadline:
			return nil, fmt.Errorf("%s: no %s within %s", c.name, event, timeout)
		}
	}
}

func (c *child) stop() error {
	_ = c.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-c.done:
		return nil
	case <-time.After(15 * time.Second):
		_ = c.cmd.Process.Kill()
		<-c.done
		return fmt.Errorf("%s did not stop on SIGTERM", c.name)
	}
}

func (c *child) kill() {
	_ = c.cmd.Process.Kill()
	<-c.done
}

// usage returns RSS bytes and CPU time from ps (macOS and Linux).
func (c *child) usage() (int64, time.Duration) {
	out, err := exec.Command("ps", "-o", "rss=,time=", "-p", strconv.Itoa(c.cmd.Process.Pid)).Output()
	if err != nil {
		return 0, 0
	}
	fields := strings.Fields(string(out))
	if len(fields) != 2 {
		return 0, 0
	}
	kb, _ := strconv.ParseInt(fields[0], 10, 64)
	var seconds float64
	for _, part := range strings.Split(fields[1], ":") {
		n, _ := strconv.ParseFloat(part, 64)
		seconds = seconds*60 + n
	}
	return kb * 1024, time.Duration(seconds * float64(time.Second))
}

func (c *child) maxRSS() int64 {
	if c.state == nil {
		return 0
	}
	ru, ok := c.state.SysUsage().(*syscall.Rusage)
	if !ok {
		return 0
	}
	return ru.Maxrss // bytes on macOS
}

// rssSampler records the maximum ps RSS of a child until stopped.
func rssSampler(c *child) (stop func() int64) {
	var peak int64
	quit := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(50 * time.Millisecond)
		defer t.Stop()
		for {
			if rss, _ := c.usage(); rss > peak {
				peak = rss
			}
			select {
			case <-quit:
				return
			case <-t.C:
			}
		}
	}()
	return func() int64 { close(quit); <-finished; return peak }
}

// extraServeFlags and extraWorkerFlags go to every serve and worker child
// (tuning variants).
var extraServeFlags, extraWorkerFlags []string

func workerArgs(dbPath, id string) []string {
	return append([]string{"worker", "--db", dbPath, "--id", id}, extraWorkerFlags...)
}

func startServer(outDir, name, dbPath string) (*child, string, time.Duration, error) {
	c, err := startChild(outDir, name, append([]string{"serve", "--db", dbPath}, extraServeFlags...)...)
	if err != nil {
		return nil, "", 0, err
	}
	ev, err := c.waitEvent("listening", 30*time.Second)
	if err != nil {
		return nil, "", 0, err
	}
	base := "http://" + ev["addr"].(string)
	for {
		resp, err := http.Get(base + "/api/health")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return c, base, time.Since(c.started), nil
			}
		}
		time.Sleep(time.Millisecond)
	}
}

var httpClient = &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 64}, Timeout: 60 * time.Second}

func postJSON(url string, body []byte, out any) error {
	resp, err := httpClient.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("POST %s: %d %s", url, resp.StatusCode, data)
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func getJSON(url string, out any) error {
	resp, err := httpClient.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}

// ingestBatch is the batch of scripts/measure (#490): one trace, 20 spans,
// 10 events, about 31 KB of JSON.
func ingestBatch(prefix string, i int) []byte {
	traceID := fmt.Sprintf("%s-%d", prefix, i)
	t0 := time.Now().UTC()
	at := func(ms int) string { return t0.Add(time.Duration(ms) * time.Millisecond).Format(time.RFC3339Nano) }
	blob := strings.Repeat("x", 500)
	spans := make([]map[string]any, 0, 20)
	events := make([]map[string]any, 0, 10)
	for j := range 20 {
		spanID := fmt.Sprintf("s%d", j)
		span := map[string]any{
			"trace_id": traceID, "span_id": spanID, "name": fmt.Sprintf("step-%d", j),
			"type": "tool", "status": "completed", "start_time": at(j * 10), "end_time": at(j*10 + 8),
			"input": map[string]any{"prompt": blob}, "output": map[string]any{"text": blob},
			"model": "m", "prompt_tokens": 100, "completion_tokens": 50, "total_cost": 0.001,
			"sequence": j, "depth": min(j, 1),
		}
		if j > 0 {
			span["parent_span_id"] = "s0"
		}
		if j%2 == 1 {
			span["type"] = "llm"
		}
		spans = append(spans, span)
		if j%2 == 0 {
			events = append(events, map[string]any{
				"trace_id": traceID, "span_id": spanID, "event_type": "log", "level": "info",
				"event_ts": at(j*10 + 1), "message": "evt", "payload": map[string]any{"k": j},
			})
		}
	}
	body, _ := json.Marshal(map[string]any{
		"batch_key": traceID,
		"traces": []map[string]any{{
			"trace_id": traceID, "session_id": fmt.Sprintf("sess-%d", i%10), "name": fmt.Sprintf("trace-%d", i),
			"status": "completed", "start_time": at(0), "end_time": at(210),
			"input": map[string]any{"q": blob}, "output": map[string]any{"a": blob},
		}},
		"spans": spans, "events": events,
	})
	return body
}

// ingestLoad posts batches pre-built bodies from clients goroutines and
// returns the elapsed time.
func ingestLoad(base, prefix string, batches, clients int) (time.Duration, error) {
	bodies := make(chan []byte, batches)
	for i := range batches {
		bodies <- ingestBatch(prefix, i)
	}
	close(bodies)
	errs := make(chan error, clients)
	var wg sync.WaitGroup
	start := time.Now()
	for range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for body := range bodies {
				var resp struct {
					Status string `json:"status"`
				}
				if err := postJSON(base+"/v1/ingest?sync=true", body, &resp); err != nil {
					errs <- err
					return
				}
				if resp.Status != "ok" {
					errs <- fmt.Errorf("ingest status %q", resp.Status)
					return
				}
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	close(errs)
	return elapsed, <-errs
}

// parallel runs fn(i) for i in [0, n) on clients goroutines.
func parallel(n, clients int, fn func(int) error) error {
	next := make(chan int, n)
	for i := range n {
		next <- i
	}
	close(next)
	errs := make(chan error, clients)
	var wg sync.WaitGroup
	for range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				if err := fn(i); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	return <-errs
}

// summary returns run counts; full adds the SQL checks and integrity_check.
func summary(base string, full ...bool) (map[string]any, error) {
	var s map[string]any
	url := base + "/spike/summary"
	if len(full) > 0 && full[0] {
		url += "?full=1"
	}
	return s, getJSON(url, &s)
}

func runCount(s map[string]any, key string) int {
	runs, _ := s["runs"].(map[string]any)
	n, _ := runs[key].(float64)
	return int(n)
}

func waitRuns(base, key string, want int, timeout time.Duration) (map[string]any, error) {
	deadline := time.Now().Add(timeout)
	for {
		s, err := summary(base)
		if err != nil {
			return nil, err
		}
		if runCount(s, key) >= want {
			return summary(base, true)
		}
		if time.Now().After(deadline) {
			return s, fmt.Errorf("%s: %d of %d after %s", key, runCount(s, key), want, timeout)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func startOrders(base, prefix string, n, sleepMS int, waitSignal bool) error {
	return parallel(n, 4, func(i int) error {
		body, _ := json.Marshal(map[string]any{
			"key": fmt.Sprintf("%s-%d", prefix, i), "workflow": "spike.order",
			"input": map[string]any{"n": i, "sleep_ms": sleepMS, "wait_signal": waitSignal},
		})
		return postJSON(base+"/spike/start", body, nil)
	})
}

func signalOrders(base, prefix string, n int) error {
	return parallel(n, 4, func(i int) error {
		body, _ := json.Marshal(map[string]any{"key": fmt.Sprintf("%s-%d", prefix, i), "name": "approval", "payload": map[string]string{"by": "bench"}})
		return postJSON(base+"/spike/signal", body, nil)
	})
}

func mb(n int64) float64 { return float64(n) / (1 << 20) }

type result map[string]any

func bench(args []string) error {
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	outDir := fs.String("out", "", "results directory")
	only := fs.String("only", "", "comma-separated scenarios (ingest,engine,engine-quiet,engine3,latency,crash,lock,idle)")
	serveFlags := fs.String("serve-flags", "", "extra flags for every serve child, space separated")
	workerFlags := fs.String("worker-flags", "", "extra flags for every worker child, space separated")
	_ = fs.Parse(args)
	extraServeFlags = strings.Fields(*serveFlags)
	extraWorkerFlags = strings.Fields(*workerFlags)
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}
	scenarios := []struct {
		name string
		run  func(string) (result, error)
	}{
		{"ingest", benchIngest},
		{"engine", func(d string) (result, error) { return benchEngine(d, 1, 500, 3000) }},
		{"engine-quiet", func(d string) (result, error) { return benchEngine(d, 1, 500, 0) }},
		{"engine3", func(d string) (result, error) { return benchEngine(d, 2, 1000, 3000) }},
		{"latency", benchLatency},
		{"crash", benchCrash},
		{"lock", benchLock},
		{"idle", benchIdle},
	}
	all := map[string]any{}
	for _, s := range scenarios {
		if *only != "" && !slices.Contains(strings.Split(*only, ","), s.name) {
			continue
		}
		dir := filepath.Join(*outDir, s.name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "== %s\n", s.name)
		r, err := s.run(dir)
		if err != nil {
			r = result{"error": err.Error()}
			fmt.Fprintf(os.Stderr, "   error: %v\n", err)
		}
		all[s.name] = r
		pretty, _ := json.MarshalIndent(r, "   ", "  ")
		fmt.Fprintf(os.Stderr, "   %s\n", pretty)
		data, _ := json.MarshalIndent(r, "", "  ")
		_ = os.WriteFile(filepath.Join(dir, "result.json"), data, 0o644)
	}
	data, _ := json.MarshalIndent(all, "", "  ")
	return os.WriteFile(filepath.Join(*outDir, "results.json"), data, 0o644)
}

func benchIngest(dir string) (result, error) {
	dbPath := filepath.Join(dir, "continua.db")
	server, base, startup, err := startServer(dir, "serve", dbPath)
	if err != nil {
		return nil, err
	}
	r := result{"startup_ms": float64(startup.Microseconds()) / 1000}
	time.Sleep(5 * time.Second)
	idleRSS, _ := server.usage()
	r["idle_rss_mb"] = mb(idleRSS)

	peak := rssSampler(server)
	var measure []float64
	for run := range 3 {
		elapsed, err := ingestLoad(base, fmt.Sprintf("m%d", run), 250, 4)
		if err != nil {
			return r, err
		}
		measure = append(measure, 5000/elapsed.Seconds())
	}
	r["measure_5000_spans_4_clients_spans_per_s"] = measure
	for _, clients := range []int{4, 8} {
		elapsed, err := ingestLoad(base, fmt.Sprintf("sustained-c%d", clients), 5000, clients)
		if err != nil {
			return r, err
		}
		r[fmt.Sprintf("sustained_100000_spans_%d_clients_spans_per_s", clients)] = 100000 / elapsed.Seconds()
	}
	r["sampled_peak_rss_mb"] = mb(peak())
	var stats map[string]any
	_ = getJSON(base+"/spike/stats", &stats)
	r["server_stats"] = stats
	if err := server.stop(); err != nil {
		return r, err
	}
	r["max_rss_mb"] = mb(server.maxRSS())
	r["db_bytes"] = fileSize(dbPath) + fileSize(dbPath+"-wal")
	return r, nil
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

// benchEngine: one server (ingest + engine control + supervisor) and workers
// processes on one file. Orders start and are signalled while ingest load
// runs on the server, so both processes write all the time.
func benchEngine(dir string, workers, orders, ingestBatches int) (result, error) {
	dbPath := filepath.Join(dir, "continua.db")
	server, base, _, err := startServer(dir, "serve", dbPath)
	if err != nil {
		return nil, err
	}
	var ws []*child
	for w := range workers {
		c, err := startChild(dir, fmt.Sprintf("worker%d", w), workerArgs(dbPath, fmt.Sprintf("w%d", w))...)
		if err != nil {
			return nil, err
		}
		if _, err := c.waitEvent("worker_started", 30*time.Second); err != nil {
			return nil, err
		}
		ws = append(ws, c)
	}
	r := result{"workers": workers, "orders": orders, "ingest_batches": ingestBatches}
	start := time.Now()
	var wg sync.WaitGroup
	var ingestErr error
	var ingestElapsed time.Duration
	if ingestBatches > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ingestElapsed, ingestErr = ingestLoad(base, "eng", ingestBatches, 4)
		}()
	}
	if err := startOrders(base, "order", orders, 50, true); err != nil {
		return r, err
	}
	if _, err := waitRuns(base, "spike.order:waiting:signal", orders, 5*time.Minute); err != nil {
		return r, err
	}
	r["all_waiting_on_signal_s"] = time.Since(start).Seconds()
	if err := signalOrders(base, "order", orders); err != nil {
		return r, err
	}
	s, err := waitRuns(base, "spike.order:completed", orders, 5*time.Minute)
	if err != nil {
		return r, err
	}
	r["all_completed_s"] = time.Since(start).Seconds()
	wg.Wait()
	if ingestErr != nil {
		return r, ingestErr
	}
	if ingestBatches > 0 {
		r["concurrent_ingest_spans_per_s"] = float64(ingestBatches*20) / ingestElapsed.Seconds()
	}
	r["summary"] = s
	var busy float64
	for _, c := range ws {
		if err := c.stop(); err != nil {
			return r, err
		}
		st := c.find("worker_stats")
		delete(st, "signal_latency_us")
		r[c.name] = st
		busy += st["busy"].(float64)
	}
	if err := server.stop(); err != nil {
		return r, err
	}
	st := server.find("server_stats")
	r["server"] = st
	busy += st["busy"].(float64)
	r["sqlite_busy_total"] = busy
	return r, nil
}

func latencySummary(samples []float64) map[string]float64 {
	if len(samples) == 0 {
		return nil
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	at := func(q float64) float64 { return sorted[int(q*float64(len(sorted)-1))] / 1000 }
	return map[string]float64{"n": float64(len(sorted)), "p50_ms": at(0.5), "p95_ms": at(0.95), "p99_ms": at(0.99), "max_ms": sorted[len(sorted)-1] / 1000}
}

// benchLatency: a signal sent through the server wakes a worker process. The
// latency is from the bench's send (before the HTTP call) to the worker's
// claim of the woken run.
func benchLatency(dir string) (result, error) {
	dbPath := filepath.Join(dir, "continua.db")
	server, base, _, err := startServer(dir, "serve", dbPath)
	if err != nil {
		return nil, err
	}
	worker, err := startChild(dir, "worker", workerArgs(dbPath, "w0")...)
	if err != nil {
		return nil, err
	}
	if _, err := worker.waitEvent("worker_started", 30*time.Second); err != nil {
		return nil, err
	}
	const n = 200
	// phase starts n pings, waits until all wait, then signals them one by one.
	// Completed pings accumulate, so done is the completed count to wait for.
	phase := func(prefix string, done int) error {
		if err := parallel(n, 4, func(i int) error {
			body, _ := json.Marshal(map[string]any{"key": fmt.Sprintf("%s-%d", prefix, i), "workflow": "spike.ping"})
			return postJSON(base+"/spike/start", body, nil)
		}); err != nil {
			return err
		}
		if _, err := waitRuns(base, "spike.ping:waiting:signal", n, time.Minute); err != nil {
			return err
		}
		for i := range n {
			time.Sleep(time.Duration(20+rand.IntN(20)) * time.Millisecond)
			body, _ := json.Marshal(map[string]any{"key": fmt.Sprintf("%s-%d", prefix, i), "name": "ping",
				"payload": map[string]int64{"sent_unix_ns": time.Now().UnixNano()}})
			if err := postJSON(base+"/spike/signal", body, nil); err != nil {
				return err
			}
		}
		_, err := waitRuns(base, "spike.ping:completed", done, time.Minute)
		return err
	}
	if err := phase("idle", n); err != nil {
		return nil, err
	}
	// Second phase under continuous ingest load on the server.
	stopLoad := make(chan struct{})
	loadDone := make(chan error, 1)
	go func() {
		for i := 0; ; i++ {
			select {
			case <-stopLoad:
				loadDone <- nil
				return
			default:
			}
			if _, err := ingestLoad(base, fmt.Sprintf("lat%d", i), 200, 4); err != nil {
				loadDone <- err
				return
			}
		}
	}()
	time.Sleep(200 * time.Millisecond)
	if err := phase("loaded", 2*n); err != nil {
		return nil, err
	}
	close(stopLoad)
	if err := <-loadDone; err != nil {
		return nil, err
	}
	if err := worker.stop(); err != nil {
		return nil, err
	}
	if err := server.stop(); err != nil {
		return nil, err
	}
	stats := worker.find("worker_stats")
	raw, _ := stats["signal_latency_us"].([]any)
	var samples []float64
	for _, v := range raw {
		samples = append(samples, v.(float64))
	}
	r := result{"worker_busy": stats["busy"], "server_busy": server.find("server_stats")["busy"],
		"serve_flags": strings.Join(extraServeFlags, " "), "worker_flags": strings.Join(extraWorkerFlags, " ")}
	if len(samples) >= 2*n {
		r["idle"] = latencySummary(samples[:n])
		r["under_ingest_load"] = latencySummary(samples[n:])
	} else {
		r["all"] = latencySummary(samples)
	}
	return r, nil
}

// benchCrash: SIGKILL the worker three times mid-flight; a new worker process
// recovers each time through lease expiry and replay.
func benchCrash(dir string) (result, error) {
	dbPath := filepath.Join(dir, "continua.db")
	server, base, _, err := startServer(dir, "serve", dbPath)
	if err != nil {
		return nil, err
	}
	const orders = 300
	r := result{"orders": orders, "lease_s": 5}
	if err := startOrders(base, "order", orders, 100, false); err != nil {
		return r, err
	}
	var kills []map[string]any
	for k := range 3 {
		w, err := startChild(dir, fmt.Sprintf("worker%d", k), workerArgs(dbPath, fmt.Sprintf("w%d", k))...)
		if err != nil {
			return r, err
		}
		if _, err := w.waitEvent("worker_started", 30*time.Second); err != nil {
			return r, err
		}
		time.Sleep(time.Duration(150+rand.IntN(400)) * time.Millisecond)
		w.kill()
		s, _ := summary(base)
		kills = append(kills, map[string]any{"after_kill": s["runs"]})
	}
	r["kills"] = kills
	last, err := startChild(dir, "worker-final", workerArgs(dbPath, "w-final")...)
	if err != nil {
		return r, err
	}
	start := time.Now()
	s, err := waitRuns(base, "spike.order:completed", orders, 3*time.Minute)
	if err != nil {
		return r, err
	}
	r["recovery_s"] = time.Since(start).Seconds()
	r["summary"] = s
	if err := last.stop(); err != nil {
		return r, err
	}
	r["final_worker_busy"] = last.find("worker_stats")["busy"]
	if err := server.stop(); err != nil {
		return r, err
	}
	r["server_busy"] = server.find("server_stats")["busy"]
	return r, nil
}

// benchLock: two servers on one workspace; only one runs the supervisor, and
// the other takes over after the owner is killed.
func benchLock(dir string) (result, error) {
	dbPath := filepath.Join(dir, "continua.db")
	a, _, _, err := startServer(dir, "serveA", dbPath)
	if err != nil {
		return nil, err
	}
	if _, err := a.waitEvent("supervisor_started", 5*time.Second); err != nil {
		return nil, err
	}
	b, baseB, _, err := startServer(dir, "serveB", dbPath)
	if err != nil {
		return nil, err
	}
	notStarted, err := b.waitEvent("supervisor_not_started", 5*time.Second)
	if err != nil {
		return nil, err
	}
	time.Sleep(time.Second)
	r := result{
		"a_supervisor":               a.find("supervisor_started") != nil,
		"b_not_started_reason":       notStarted["reason"],
		"b_supervisor_while_a_alive": b.find("supervisor_started") != nil,
	}
	var stats map[string]any
	if err := getJSON(baseB+"/spike/stats", &stats); err != nil {
		return r, err
	}
	r["b_serves_http_while_not_supervisor"] = true
	killed := time.Now()
	a.kill()
	ev, err := b.waitEvent("supervisor_started", 10*time.Second)
	if err != nil {
		return r, err
	}
	r["takeover_ms"] = float64(int64(ev["at_us"].(float64))-killed.UnixMicro()) / 1000
	r["lock_retry_ms"] = 200
	return r, b.stop()
}

// benchIdle: CPU and RSS of an idle server and worker over 20 s.
func benchIdle(dir string) (result, error) {
	dbPath := filepath.Join(dir, "continua.db")
	server, _, _, err := startServer(dir, "serve", dbPath)
	if err != nil {
		return nil, err
	}
	w, err := startChild(dir, "worker", workerArgs(dbPath, "w0")...)
	if err != nil {
		return nil, err
	}
	if _, err := w.waitEvent("worker_started", 30*time.Second); err != nil {
		return nil, err
	}
	time.Sleep(3 * time.Second)
	sRSS0, sCPU0 := server.usage()
	wRSS0, wCPU0 := w.usage()
	const window = 20 * time.Second
	time.Sleep(window)
	sRSS1, sCPU1 := server.usage()
	wRSS1, wCPU1 := w.usage()
	r := result{
		"window_s":       window.Seconds(),
		"server_cpu_pct": 100 * (sCPU1 - sCPU0).Seconds() / window.Seconds(),
		"worker_cpu_pct": 100 * (wCPU1 - wCPU0).Seconds() / window.Seconds(),
		"server_rss_mb":  mb(max(sRSS0, sRSS1)),
		"worker_rss_mb":  mb(max(wRSS0, wRSS1)),
		"serve_flags":    strings.Join(extraServeFlags, " "),
		"worker_flags":   strings.Join(extraWorkerFlags, " "),
		"note":           "ps CPU time has 10 ms resolution on macOS",
	}
	if err := w.stop(); err != nil {
		return r, err
	}
	r["worker_write_txs"] = w.find("worker_stats")["write_txs"]
	if err := server.stop(); err != nil {
		return r, err
	}
	r["server_write_txs"] = server.find("server_stats")["write_txs"]
	return r, nil
}
