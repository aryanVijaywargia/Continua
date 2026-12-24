//go:build unix

// Command measure records the local cost of running the Continua server:
// startup time, idle memory, CPU and database writes, and a 5,000-span ingest.
// Run it with `make measure`. It builds the server into a temp dir. By default
// the server stores its data in SQLite in a temp CONTINUA_HOME, as a user's
// server does; with MEASURE_STORE=postgres it creates and drops its own
// database on the Postgres server at MEASURE_POSTGRES_URL.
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
)

var client = &http.Client{Timeout: 10 * time.Second}

func main() {
	// Ctrl-C or SIGTERM cancels the run; the deferred cleanup in run still
	// stops the server and drops the database.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx)
	interrupted := ctx.Err() != nil
	stop()
	switch {
	case interrupted:
		// 130, as a shell gives a command that SIGINT ended, so that make ai-gate stops.
		slog.Error("measure stopped by a signal")
		os.Exit(130)
	case err != nil:
		slog.Error("measure failed", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	tmp, err := os.MkdirTemp("", "continua-measure-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	bin := filepath.Join(tmp, "continua")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, "./cmd/continua").CombinedOutput(); err != nil {
		return fmt.Errorf("build server: %w\n%s", err, out)
	}

	var db database
	switch name := os.Getenv("MEASURE_STORE"); name {
	case "", "sqlite":
		db, err = newSQLiteDatabase(ctx, filepath.Join(tmp, "home"))
	case "postgres":
		db, err = newPostgresDatabase(ctx)
	default:
		err = fmt.Errorf("MEASURE_STORE=%q: want sqlite or postgres", name)
	}
	if err != nil {
		return err
	}
	defer db.close()
	env := append(os.Environ(), append(db.env(), "HOST=127.0.0.1")...)
	aiMode := os.Getenv("MEASURE_AI") == "1"
	window, batches := idleWindow, ingestBatches
	var stub *embedServer
	if aiMode {
		window, batches = aiIdleWindow, aiIngestBatches
		stub = newEmbedServer()
		defer stub.Close()
		env = append(env, stub.env()...)
	}

	// The first start applies the migrations, so its time does not count.
	first, err := startServer(ctx, bin, env)
	if err != nil {
		return err
	}
	if _, err := first.stop(); err != nil {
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
	idle, err := measureIdle(ctx, srv.cmd.Process.Pid, db, window)
	if err != nil {
		return err
	}
	ingestTime, err := ingest(ctx, srv.baseURL, "measure", batches)
	if err != nil {
		return err
	}
	var ai *aiResult
	if aiMode {
		if ai, err = measureAI(ctx, srv, db, stub, batches); err != nil {
			return err
		}
	}
	state, err := srv.stop()
	if err != nil {
		return err
	}

	commit := "unknown" // outside a git checkout
	if out, err := exec.Command("git", "rev-parse", "--short", "HEAD").Output(); err == nil {
		commit = strings.TrimSpace(string(out))
	}
	spans := batches * spansPerBatch
	fmt.Printf("Commit %s, %s/%s, %s, %s\n\n", commit, runtime.GOOS, runtime.GOARCH, runtime.Version(), db.name())
	if aiMode {
		fmt.Printf("MEASURE_AI=1: the AI features are in use, with a local embedding stub. The first rows are before the first AI request.\n\n")
	}
	fmt.Println("| Metric | Value |")
	fmt.Println("|---|---|")
	fmt.Printf("| Startup to healthy (median of %d) | %d ms |\n", startupRuns, startups[len(startups)/2].Milliseconds())
	fmt.Printf("| Idle RSS | %.1f MB |\n", megabytes(idle.rss))
	fmt.Printf("| Idle memory: RSS without the clean pages of files | %.1f MB |\n", megabytes(idle.memory))
	fmt.Printf("| Idle CPU (%s) | %.2f %% of one core |\n", window, idle.cpuPercent)
	fmt.Printf("| %s | %s |\n", db.writesLabel(), idle.writes)
	fmt.Printf("| Ingest %d spans (%d batches, %d clients, sync) | %.2f s, %.0f spans/s |\n", spans, batches, ingestClients, ingestTime.Seconds(), float64(spans)/ingestTime.Seconds())
	if ai != nil {
		ai.print(db)
	}
	fmt.Printf("| Peak RSS (whole run, includes ingest) | %.1f MB |\n", megabytes(peakRSS(state)))
	if ai != nil {
		return ai.gate(idle, float64(spans)/ingestTime.Seconds())
	}
	return nil
}

// idleResult is the cost of the server over an idle window.
type idleResult struct {
	rss int64
	// memory is the part of rss that the OS cannot drop at once (see privateMemory).
	memory     int64
	cpuPercent float64
	// writes is the database's row of the report, and delta the count it shows.
	writes string
	delta  int64
}

// measureIdle waits idleSettle, then measures the server over window.
func measureIdle(ctx context.Context, pid int, db database, window time.Duration) (idleResult, error) {
	if err := pause(ctx, idleSettle); err != nil {
		return idleResult{}, err
	}
	_, cpuBefore, err := usage(pid)
	if err != nil {
		return idleResult{}, err
	}
	writesBefore, err := db.writes(ctx)
	if err != nil {
		return idleResult{}, err
	}
	if err := pause(ctx, window); err != nil {
		return idleResult{}, err
	}
	rss, cpuAfter, err := usage(pid)
	if err != nil {
		return idleResult{}, err
	}
	memory, err := privateMemory(pid)
	if err != nil {
		return idleResult{}, err
	}
	writesAfter, err := db.writes(ctx)
	if err != nil {
		return idleResult{}, err
	}
	return idleResult{
		rss:        rss,
		memory:     memory,
		cpuPercent: 100 * (cpuAfter - cpuBefore).Seconds() / window.Seconds(),
		writes:     db.idleWrites(writesBefore, writesAfter, window),
		delta:      writesAfter - writesBefore,
	}, nil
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

// database is the store that the measured server writes to.
type database interface {
	// name names the database in the report header.
	name() string
	// env selects the database for the server.
	env() []string
	// writes counts the writes to the database so far. idleWrites reports the
	// writes between two counts, in the row that writesLabel names.
	writes(ctx context.Context) (int64, error)
	writesLabel() string
	idleWrites(before, after int64, window time.Duration) string
	close()
}

// sqliteDatabase is the SQLite file in a CONTINUA_HOME, the default store.
type sqliteDatabase struct {
	home    string
	version string
}

func newSQLiteDatabase(ctx context.Context, home string) (*sqliteDatabase, error) {
	out, err := exec.CommandContext(ctx, "go", "list", "-m", "-f", "{{.Version}}", "modernc.org/sqlite").Output()
	if err != nil {
		return nil, fmt.Errorf("read the SQLite driver version: %w", err)
	}
	return &sqliteDatabase{home: home, version: strings.TrimSpace(string(out))}, nil
}

func (d *sqliteDatabase) name() string {
	return "SQLite (modernc.org/sqlite " + d.version + ")"
}

func (d *sqliteDatabase) env() []string {
	return []string{"DATABASE_URL=", "CONTINUA_HOME=" + d.home}
}

// writes returns the bytes of the database file and its WAL. A commit appends
// its pages to the WAL, so an idle server that writes grows the WAL, until a
// checkpoint, which needs 1,000 pages of commits.
func (d *sqliteDatabase) writes(context.Context) (int64, error) {
	var size int64
	for _, file := range []string{"continua.db", "continua.db-wal"} {
		info, err := os.Stat(filepath.Join(d.home, file))
		if err != nil {
			return 0, err
		}
		size += info.Size()
	}
	return size, nil
}

func (d *sqliteDatabase) writesLabel() string { return "Idle growth of continua.db and its WAL" }

func (d *sqliteDatabase) idleWrites(before, after int64, _ time.Duration) string {
	return fmt.Sprintf("%d bytes", after-before)
}

func (d *sqliteDatabase) close() {}

// postgresDatabase is a database that measure creates on the Postgres server at
// MEASURE_POSTGRES_URL, and drops at close.
type postgresDatabase struct {
	admin   *pgxpool.Pool
	dbName  string
	url     string
	version string
}

func newPostgresDatabase(ctx context.Context) (_ *postgresDatabase, err error) {
	adminURL := os.Getenv("MEASURE_POSTGRES_URL")
	if adminURL == "" {
		adminURL = "postgres://continua:continua@localhost:5432/postgres?sslmode=disable"
	}
	admin, err := pgxpool.New(ctx, adminURL)
	if err != nil {
		return nil, fmt.Errorf("connect to postgres: %w", err)
	}
	defer func() {
		if err != nil {
			admin.Close()
		}
	}()
	d := &postgresDatabase{admin: admin, dbName: fmt.Sprintf("continua_measure_%d", time.Now().UnixNano())}
	if err := admin.QueryRow(ctx, "SHOW server_version").Scan(&d.version); err != nil {
		return nil, fmt.Errorf("connect to postgres: %w", err)
	}
	dbURL, err := url.Parse(adminURL)
	if err != nil {
		return nil, err
	}
	dbURL.Path = "/" + d.dbName
	d.url = dbURL.String()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{d.dbName}.Sanitize()); err != nil {
		return nil, fmt.Errorf("create database: %w", err)
	}
	return d, nil
}

func (d *postgresDatabase) name() string { return "PostgreSQL " + d.version }

func (d *postgresDatabase) env() []string { return []string{"DATABASE_URL=" + d.url} }

// writes returns the transactions of the database in pg_stat_database.
func (d *postgresDatabase) writes(ctx context.Context) (int64, error) {
	var n int64
	err := d.admin.QueryRow(ctx, "SELECT xact_commit + xact_rollback FROM pg_stat_database WHERE datname = $1", d.dbName).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("read pg_stat_database: %w", err)
	}
	return n, nil
}

func (d *postgresDatabase) writesLabel() string { return "Idle SQL transactions" }

func (d *postgresDatabase) idleWrites(before, after int64, window time.Duration) string {
	return fmt.Sprintf("%d in %s, %.1f per second", after-before, window, float64(after-before)/window.Seconds())
}

// close drops the database, also after a cancelled run.
func (d *postgresDatabase) close() {
	if _, err := d.admin.Exec(context.Background(), "DROP DATABASE "+pgx.Identifier{d.dbName}.Sanitize()+" WITH (FORCE)"); err != nil {
		slog.Warn("drop measure database", "database", d.dbName, "err", err)
	}
	d.admin.Close()
}

// ingest posts n synchronous batches from ingestClients clients. prefix keeps the
// traces of two ingests apart.
func ingest(ctx context.Context, baseURL, prefix string, n int) (time.Duration, error) {
	bodies := make(chan []byte, n)
	for i := range n {
		body, err := json.Marshal(batch(prefix, i))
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
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/ingest", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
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
func batch(prefix string, i int) map[string]any {
	traceID := fmt.Sprintf("%s-%d", prefix, i)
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

// privateMemory returns the memory of a running process without the clean pages of the
// files that it maps, such as the code of its binary: the OS drops those at once when it
// needs the memory, and reads them again from the file. RSS counts them while they stay
// resident, and on macOS that changes from run to run by up to 20 MB (#737). On macOS
// the value is the physical footprint, the Memory column of Activity Monitor; on Linux,
// RssAnon plus RssShmem.
func privateMemory(pid int) (int64, error) {
	if runtime.GOOS == "linux" {
		return procPrivateMemory(pid)
	}
	out, err := exec.Command("vmmap", "--summary", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, fmt.Errorf("vmmap: %w", err)
	}
	for line := range strings.Lines(string(out)) {
		if value, ok := strings.CutPrefix(line, "Physical footprint:"); ok {
			return parseSize(strings.TrimSpace(value))
		}
	}
	return 0, fmt.Errorf("vmmap: no physical footprint in %q", out)
}

// parseSize parses a size of vmmap, such as 512K, 25.7M or 1.2G.
func parseSize(value string) (int64, error) {
	shift := map[byte]int{'K': 10, 'M': 20, 'G': 30}
	unit, ok := shift[value[len(value)-1]]
	if ok {
		value = value[:len(value)-1]
	}
	n, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, fmt.Errorf("vmmap size %q: %w", value, err)
	}
	return int64(n * float64(int64(1)<<unit)), nil
}

func procPrivateMemory(pid int) (int64, error) {
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return 0, err
	}
	var kb int64
	for line := range strings.Lines(string(status)) {
		name, value, _ := strings.Cut(line, ":")
		if name != "RssAnon" && name != "RssShmem" {
			continue
		}
		n, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimSpace(value), " kB"), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("/proc/%d/status %s: %w", pid, name, err)
		}
		kb += n
	}
	return kb * 1024, nil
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
