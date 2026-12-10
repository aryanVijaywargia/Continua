//go:build unix

// Command measure records the local cost of running the Continua server:
// startup time, idle memory, CPU and SQL load, and a 5,000-span ingest. Run it
// with `make measure`. It builds the server into a temp dir, and it creates and
// drops its own database on the Postgres server at MEASURE_POSTGRES_URL.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/continua-ai/continua/internal/api/middleware"
)

const (
	startupRuns = 3
	// Postgres flushes an idle backend's statistics within 10 s, so the idle
	// window starts after that to leave startup transactions out.
	idleSettle    = 11 * time.Second
	idleWindow    = 30 * time.Second
	ingestBatches = 250
	spansPerBatch = 20
	ingestClients = 4
	apiKey        = "pk_measure"
)

var client = &http.Client{Timeout: 10 * time.Second}

func main() {
	// Ctrl-C or SIGTERM cancels the run; the deferred cleanup in run still
	// stops the server and drops the database.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx)
	stop()
	if err != nil {
		slog.Error("measure failed", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	adminURL := os.Getenv("MEASURE_POSTGRES_URL")
	if adminURL == "" {
		adminURL = "postgres://continua:continua@localhost:5432/postgres?sslmode=disable"
	}
	admin, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		return fmt.Errorf("connect to postgres: %w", err)
	}
	defer admin.Close()
	var pgVersion string
	if err := admin.QueryRow(ctx, "SHOW server_version").Scan(&pgVersion); err != nil {
		return fmt.Errorf("connect to postgres: %w", err)
	}

	tmp, err := os.MkdirTemp("", "continua-measure-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	bin := filepath.Join(tmp, "continua")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, "./cmd/continua").CombinedOutput(); err != nil {
		return fmt.Errorf("build server: %w\n%s", err, out)
	}

	dbName := fmt.Sprintf("continua_measure_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{dbName}.Sanitize()); err != nil {
		return fmt.Errorf("create database: %w", err)
	}
	defer func() {
		if _, err := admin.Exec(context.WithoutCancel(ctx), "DROP DATABASE "+pgx.Identifier{dbName}.Sanitize()+" WITH (FORCE)"); err != nil {
			slog.Warn("drop measure database", "database", dbName, "err", err)
		}
	}()
	dbURL, err := url.Parse(adminURL)
	if err != nil {
		return err
	}
	dbURL.Path = "/" + dbName
	env := append(os.Environ(), "DATABASE_URL="+dbURL.String(), "HOST=127.0.0.1")

	migrate := exec.CommandContext(ctx, bin, "migrate", "up")
	migrate.Env = env
	if out, err := migrate.CombinedOutput(); err != nil {
		return fmt.Errorf("migrate: %w\n%s", err, out)
	}
	if err := createProject(ctx, dbURL.String()); err != nil {
		return err
	}

	startups := make([]time.Duration, 0, startupRuns)
	for range startupRuns {
		srv, err := startServer(ctx, bin, env)
		if err != nil {
			return err
		}
		startups = append(startups, srv.startup)
		if _, err := srv.stop(); err != nil {
			return err
		}
	}
	slices.Sort(startups)

	srv, err := startServer(ctx, bin, env)
	if err != nil {
		return err
	}
	defer func() { _ = srv.cmd.Process.Kill() }() // stops the server on an early return
	if err := pause(ctx, idleSettle); err != nil {
		return err
	}
	_, cpuBefore, err := usage(srv.cmd.Process.Pid)
	if err != nil {
		return err
	}
	txBefore, err := transactions(ctx, admin, dbName)
	if err != nil {
		return err
	}
	if err := pause(ctx, idleWindow); err != nil {
		return err
	}
	idleRSS, cpuAfter, err := usage(srv.cmd.Process.Pid)
	if err != nil {
		return err
	}
	txAfter, err := transactions(ctx, admin, dbName)
	if err != nil {
		return err
	}

	ingestTime, err := ingest(ctx, srv.baseURL)
	if err != nil {
		return err
	}
	state, err := srv.stop()
	if err != nil {
		return err
	}

	commit := "unknown" // outside a git checkout
	if out, err := exec.Command("git", "rev-parse", "--short", "HEAD").Output(); err == nil {
		commit = strings.TrimSpace(string(out))
	}
	spans := ingestBatches * spansPerBatch
	fmt.Printf("Commit %s, %s/%s, %s, PostgreSQL %s\n\n", commit, runtime.GOOS, runtime.GOARCH, runtime.Version(), pgVersion)
	fmt.Println("| Metric | Value |")
	fmt.Println("|---|---|")
	fmt.Printf("| Startup to healthy (median of %d) | %d ms |\n", startupRuns, startups[len(startups)/2].Milliseconds())
	fmt.Printf("| Idle RSS | %.1f MB |\n", megabytes(idleRSS))
	fmt.Printf("| Idle CPU (%s) | %.2f %% of one core |\n", idleWindow, 100*(cpuAfter-cpuBefore).Seconds()/idleWindow.Seconds())
	fmt.Printf("| Idle SQL transactions | %.1f per second |\n", float64(txAfter-txBefore)/idleWindow.Seconds())
	fmt.Printf("| Ingest %d spans (%d batches, %d clients, sync) | %.2f s, %.0f spans/s |\n", spans, ingestBatches, ingestClients, ingestTime.Seconds(), float64(spans)/ingestTime.Seconds())
	fmt.Printf("| Peak RSS (whole run, includes ingest) | %.1f MB |\n", megabytes(peakRSS(state)))
	return nil
}

func createProject(ctx context.Context, dbURL string) error {
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("connect to measure database: %w", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "INSERT INTO projects (name, api_key_hash) VALUES ('measure', $1)", middleware.HashAPIKey(apiKey)); err != nil {
		return fmt.Errorf("create project: %w", err)
	}
	return nil
}

type server struct {
	cmd     *exec.Cmd
	output  *bytes.Buffer
	baseURL string
	startup time.Duration
}

// startServer runs `continua serve` on a free port and waits for /api/health.
func startServer(ctx context.Context, bin string, env []string) (*server, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	if err := listener.Close(); err != nil {
		return nil, err
	}

	output := &bytes.Buffer{}
	cmd := exec.Command(bin, "serve")
	cmd.Env = append(slices.Clip(env), "PORT="+port)
	cmd.Stdout, cmd.Stderr = output, output
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start server: %w", err)
	}
	srv := &server{cmd: cmd, output: output, baseURL: "http://127.0.0.1:" + port}
	for deadline := start.Add(30 * time.Second); time.Now().Before(deadline) && ctx.Err() == nil; time.Sleep(5 * time.Millisecond) {
		resp, err := client.Get(srv.baseURL + "/api/health")
		if err != nil {
			continue
		}
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			srv.startup = time.Since(start)
			return srv, nil
		}
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("server not healthy after 30 s:\n%s", output)
}

// stop sends SIGINT, waits for a graceful exit, and returns the process state.
func (s *server) stop() (*os.ProcessState, error) {
	if err := s.cmd.Process.Signal(os.Interrupt); err != nil {
		return nil, err
	}
	if err := s.cmd.Wait(); err != nil {
		return nil, fmt.Errorf("server exit: %w\n%s", err, s.output)
	}
	return s.cmd.ProcessState, nil
}

// pause waits for d, or returns early when the run is cancelled.
func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func transactions(ctx context.Context, admin *pgxpool.Pool, dbName string) (int64, error) {
	var n int64
	err := admin.QueryRow(ctx, "SELECT xact_commit + xact_rollback FROM pg_stat_database WHERE datname = $1", dbName).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("read pg_stat_database: %w", err)
	}
	return n, nil
}

// ingest posts ingestBatches synchronous batches from ingestClients clients.
func ingest(ctx context.Context, baseURL string) (time.Duration, error) {
	bodies := make(chan []byte, ingestBatches)
	for i := range ingestBatches {
		body, err := json.Marshal(batch(i))
		if err != nil {
			return 0, err
		}
		bodies <- body
	}
	close(bodies)

	errs := make(chan error, ingestClients)
	var wg sync.WaitGroup
	start := time.Now()
	for range ingestClients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for body := range bodies {
				if err := post(ctx, baseURL, body); err != nil {
					errs <- err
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

func post(ctx context.Context, baseURL string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/ingest?sync=true", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("ingest: %w", err)
	}
	defer resp.Body.Close()
	msg, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ingest: status %d: %s", resp.StatusCode, msg)
	}
	return nil
}

// batch is one trace with spansPerBatch spans and an event on every second
// span, about 1 KB of payload per span.
func batch(i int) map[string]any {
	traceID := fmt.Sprintf("measure-%d", i)
	t0 := time.Now().UTC()
	at := func(ms int) string { return t0.Add(time.Duration(ms) * time.Millisecond).Format(time.RFC3339Nano) }
	blob := strings.Repeat("x", 500)

	spans := make([]map[string]any, 0, spansPerBatch)
	events := make([]map[string]any, 0, spansPerBatch/2)
	for j := range spansPerBatch {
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
	return map[string]any{
		"batch_key": traceID,
		"traces": []map[string]any{{
			"trace_id": traceID, "session_id": fmt.Sprintf("sess-%d", i%10), "name": fmt.Sprintf("trace-%d", i),
			"status": "completed", "start_time": at(0), "end_time": at(210),
			"input": map[string]any{"q": blob}, "output": map[string]any{"a": blob},
		}},
		"spans":  spans,
		"events": events,
	}
}

// usage returns the resident memory in bytes and the total CPU time of a
// running process: from /proc on Linux, from ps elsewhere.
func usage(pid int) (int64, time.Duration, error) {
	if runtime.GOOS == "linux" {
		return procUsage(pid)
	}
	out, err := exec.Command("ps", "-o", "rss=,time=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, 0, fmt.Errorf("ps: %w", err)
	}
	fields := strings.Fields(string(out))
	if len(fields) != 2 {
		return 0, 0, fmt.Errorf("ps: unexpected output %q", out)
	}
	rssKB, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return 0, 0, fmt.Errorf("ps rss: %w", err)
	}
	cpu, err := parseCPUTime(fields[1])
	if err != nil {
		return 0, 0, err
	}
	return rssKB * 1024, cpu, nil
}

// parseCPUTime parses the ps time column, [[hh:]mm:]ss[.cc].
func parseCPUTime(value string) (time.Duration, error) {
	var seconds float64
	for _, part := range strings.Split(value, ":") {
		n, err := strconv.ParseFloat(part, 64)
		if err != nil {
			return 0, fmt.Errorf("ps time %q: %w", value, err)
		}
		seconds = seconds*60 + n
	}
	return time.Duration(seconds * float64(time.Second)), nil
}

func procUsage(pid int) (int64, time.Duration, error) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, 0, err
	}
	// Fields after the parenthesized command name start at field 3 (state);
	// utime, stime and rss are fields 14, 15 and 24 of proc(5).
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	var ticks [3]int64
	for i, field := range []int{14, 15, 24} {
		if ticks[i], err = strconv.ParseInt(fields[field-3], 10, 64); err != nil {
			return 0, 0, fmt.Errorf("/proc/%d/stat: %w", pid, err)
		}
	}
	const clockTicksPerSecond = 100 // USER_HZ
	cpu := time.Duration(ticks[0]+ticks[1]) * time.Second / clockTicksPerSecond
	return ticks[2] * int64(os.Getpagesize()), cpu, nil
}

// peakRSS returns the maximum resident memory of an exited process in bytes.
func peakRSS(state *os.ProcessState) int64 {
	rusage, ok := state.SysUsage().(*syscall.Rusage)
	if !ok {
		return 0
	}
	if runtime.GOOS == "darwin" {
		return rusage.Maxrss // bytes on macOS, kilobytes on Linux
	}
	return rusage.Maxrss * 1024
}

func megabytes(n int64) float64 {
	return float64(n) / (1 << 20)
}
