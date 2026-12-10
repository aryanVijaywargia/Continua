// Command lfspike is the throwaway harness for the SQLite go/no-go spike
// (#447). It is not a product command.
//
//	lfspike serve  --db F --addr A   ingest over HTTP + engine control + supervisor
//	lfspike worker --db F --id W     engine workflow and activity loops
//	lfspike bench  --out DIR         runs every scenario with child processes
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/engine/pkg/sqlitespike"
	"github.com/continua-ai/continua/internal/ingest"
)

//go:embed platform.sql
var platformSchema string

var projectID = uuid.MustParse("00000000-0000-0000-0000-0000000000a1")

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: lfspike serve|worker|bench [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "worker":
		err = worker(os.Args[2:])
	case "bench":
		err = bench(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "lfspike:", err)
		os.Exit(1)
	}
}

// emit writes one JSON event line to stdout for the bench to parse.
func emit(event string, fields map[string]any) {
	if fields == nil {
		fields = map[string]any{}
	}
	fields["event"] = event
	fields["pid"] = os.Getpid()
	fields["at_us"] = time.Now().UnixMicro()
	line, _ := json.Marshal(fields)
	fmt.Println(string(line))
}

func statsFields(db *sqlitespike.DB) map[string]any {
	pool, lock, hold := db.Stats.Summary()
	d := func(v sqlitespike.Dist) map[string]any {
		return map[string]any{"p50_us": v.P50.Microseconds(), "p99_us": v.P99.Microseconds(), "max_us": v.Max.Microseconds(),
			"over_100ms": v.Over100ms, "over_1s": v.Over1s}
	}
	return map[string]any{
		"busy": db.Stats.Busy.Load(), "write_txs": db.Stats.WriteTxs.Load(),
		"pool_wait": d(pool), "lock_wait": d(lock), "hold": d(hold),
	}
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
}

func newEngine(db *sqlitespike.DB) (*sqlitespike.Engine, error) {
	defs, acts, err := sqlitespike.Registries(nil)
	if err != nil {
		return nil, err
	}
	return &sqlitespike.Engine{
		DB: db, Defs: defs, Acts: acts, ProjectID: projectID,
		RunLease: 5 * time.Second, ActivityLease: 5 * time.Second, Waker: &sqlitespike.Waker{},
	}, nil
}

func migrate(ctx context.Context, db *sqlitespike.DB) error {
	if err := db.Migrate(ctx); err != nil {
		return err
	}
	return db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, platformSchema); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO projects (id, name, created_at) VALUES (?, 'local', ?)`,
			projectID.String(), time.Now().UnixMicro())
		return err
	})
}

func serve(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	dbPath := fs.String("db", "", "SQLite file")
	addr := fs.String("addr", "127.0.0.1:0", "listen address")
	watch := fs.Duration("watch", 10*time.Millisecond, "data_version poll interval")
	retry := fs.Duration("lock-retry", 200*time.Millisecond, "supervisor lock retry interval")
	synchronous := fs.String("synchronous", "NORMAL", "synchronous pragma of the write connection")
	cacheMB := fs.Int("cache-mb", 0, "page cache per connection in MB (0: SQLite default, 2 MB)")
	idV7 := fs.Bool("id-v7", false, "UUIDv7 row ids (time ordered) instead of UUIDv4")
	spanTrigger := fs.Bool("span-trigger", true, "keep the per-span trace version trigger")
	writeGate := fs.Bool("write-gate", false, "flock write gate around every write transaction")
	_ = fs.Parse(args)

	ctx, stop := signalContext()
	defer stop()
	var pragmas []string
	if *cacheMB > 0 {
		pragmas = append(pragmas, fmt.Sprintf("cache_size(-%d)", *cacheMB*1024))
	}
	db, err := sqlitespike.Open(*dbPath, *synchronous, pragmas...)
	if err != nil {
		return err
	}
	defer db.Close()
	if *writeGate {
		if err := db.EnableWriteGate(); err != nil {
			return err
		}
	}
	if err := migrate(ctx, db); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	if !*spanTrigger {
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `DROP TRIGGER IF EXISTS spans_bump_trace_version_insert; DROP TRIGGER IF EXISTS spans_bump_trace_version_update`)
			return err
		}); err != nil {
			return err
		}
	}
	store, err := newIngestStore(ctx, db, projectID.String(), *idV7)
	if err != nil {
		return err
	}
	engine, err := newEngine(db)
	if err != nil {
		return err
	}
	go func() {
		if err := engine.Waker.WatchDataVersion(ctx, db, *watch, nil); err != nil {
			emit("error", map[string]any{"where": "watcher", "error": err.Error()})
		}
	}()
	supervisor := make(chan struct{})
	go runSupervisor(ctx, engine, sqlitespike.LockPath(*dbPath), *retry, supervisor)

	validator := ingest.NewProcessor(nil, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /v1/ingest", func(w http.ResponseWriter, r *http.Request) {
		var req ingest.IngestRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := validator.Validate(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		resp, err := store.Ingest(r.Context(), &req)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})
	mux.HandleFunc("POST /spike/start", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Key      string          `json:"key"`
			Workflow string          `json:"workflow"`
			Input    json.RawMessage `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		runID, err := engine.Start(r.Context(), req.Key, req.Workflow, sqlitespike.Version, req.Input)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"run_id": runID.String()})
	})
	mux.HandleFunc("POST /spike/signal", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Key     string          `json:"key"`
			Name    string          `json:"name"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		if err := engine.Signal(r.Context(), req.Key, req.Name, req.Payload); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"accepted": true})
	})
	mux.HandleFunc("GET /spike/summary", func(w http.ResponseWriter, r *http.Request) {
		summary, err := engineSummary(r.Context(), db, r.URL.Query().Get("full") == "1")
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, summary)
	})
	mux.HandleFunc("GET /spike/stats", func(w http.ResponseWriter, _ *http.Request) {
		fields := statsFields(db)
		select {
		case <-supervisor:
			fields["supervisor"] = true
		default:
			fields["supervisor"] = false
		}
		writeJSON(w, http.StatusOK, fields)
	})

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	ln, err := listen(*addr)
	if err != nil {
		return err
	}
	emit("listening", map[string]any{"addr": ln.Addr().String()})
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	emit("server_stats", statsFields(db))
	return nil
}

// runSupervisor takes the workspace's single-owner lock and then runs the
// engine's server-side services (here: the timer service). A process that
// does not get the lock retries, so it takes over when the owner exits.
func runSupervisor(ctx context.Context, engine *sqlitespike.Engine, lockPath string, retry time.Duration, started chan<- struct{}) {
	reported := false
	for {
		lock, err := sqlitespike.TryLock(lockPath)
		if err == nil {
			defer lock.Unlock()
			emit("supervisor_started", nil)
			close(started)
			if err := sqlitespike.TimerLoop(ctx, engine, 30*time.Second); err != nil {
				emit("error", map[string]any{"where": "timer loop", "error": err.Error()})
			}
			return
		}
		if !reported {
			emit("supervisor_not_started", map[string]any{"reason": err.Error()})
			reported = true
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(retry):
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func worker(args []string) error {
	fs := flag.NewFlagSet("worker", flag.ExitOnError)
	dbPath := fs.String("db", "", "SQLite file")
	id := fs.String("id", "worker-"+uuid.NewString()[:8], "worker id")
	watch := fs.Duration("watch", 10*time.Millisecond, "data_version poll interval")
	fallback := fs.Duration("fallback", 30*time.Second, "fallback poll interval")
	concurrency := fs.Int("activity-concurrency", 4, "activity loops")
	writeGate := fs.Bool("write-gate", false, "flock write gate around every write transaction")
	_ = fs.Parse(args)

	ctx, stop := signalContext()
	defer stop()
	db, err := sqlitespike.Open(*dbPath, "FULL")
	if err != nil {
		return err
	}
	defer db.Close()
	if *writeGate {
		if err := db.EnableWriteGate(); err != nil {
			return err
		}
	}
	if err := db.Migrate(ctx); err != nil {
		return err
	}
	engine, err := newEngine(db)
	if err != nil {
		return err
	}
	var latencies []time.Duration
	engine.OnSignalConsumed = func(payload json.RawMessage, claimedAt time.Time) {
		var signal struct {
			Payload struct {
				SentUnixNS int64 `json:"sent_unix_ns"`
			} `json:"payload"`
		}
		if json.Unmarshal(payload, &signal) == nil && signal.Payload.SentUnixNS > 0 {
			latencies = append(latencies, claimedAt.Sub(time.Unix(0, signal.Payload.SentUnixNS)))
		}
	}
	go func() {
		if err := engine.Waker.WatchDataVersion(ctx, db, *watch, nil); err != nil {
			emit("error", map[string]any{"where": "watcher", "error": err.Error()})
		}
	}()
	emit("worker_started", map[string]any{"id": *id})
	loops := &sqlitespike.Loops{Engine: engine, WorkerID: *id, Fallback: *fallback, ActivityConcurrency: *concurrency}
	runErr := loops.Run(ctx)
	fields := statsFields(db)
	samples := make([]int64, len(latencies))
	for i, l := range latencies {
		samples[i] = l.Microseconds()
	}
	fields["signal_latency_us"] = samples
	emit("worker_stats", fields)
	return runErr
}
