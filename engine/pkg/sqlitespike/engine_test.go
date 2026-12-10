package sqlitespike

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	publichistory "github.com/continua-ai/continua/engine/pkg/history"
)

var testProject = uuid.MustParse("00000000-0000-0000-0000-0000000000a1")

func openTestDB(t *testing.T, path string) *DB {
	t.Helper()
	db, err := Open(path, "FULL")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return db
}

func newTestEngine(t *testing.T, db *DB, counter *StepCounter, lease time.Duration) *Engine {
	t.Helper()
	defs, acts, err := Registries(counter)
	if err != nil {
		t.Fatal(err)
	}
	return &Engine{
		DB: db, Defs: defs, Acts: acts, ProjectID: testProject,
		RunLease: lease, ActivityLease: lease, Waker: &Waker{},
	}
}

// startWorker runs the worker loops and the timer loop until the test ends or
// stop is called.
func startWorker(t *testing.T, e *Engine, id string) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	stop = func() { cancel(); wg.Wait() }
	t.Cleanup(stop)
	loops := &Loops{Engine: e, WorkerID: id, Fallback: 50 * time.Millisecond, ActivityConcurrency: 2}
	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := loops.Run(ctx); err != nil {
			t.Errorf("worker %s: %v", id, err)
		}
	}()
	go func() {
		defer wg.Done()
		if err := TimerLoop(ctx, e, 50*time.Millisecond); err != nil {
			t.Errorf("timer loop: %v", err)
		}
	}()
	return stop
}

func waitStatus(t *testing.T, e *Engine, key string, want enginedb.EngineRunLifecycleStatus) enginedb.EngineRun {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		run, err := e.RunStatus(context.Background(), key)
		if err == nil && run.Status == want {
			return run
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: status %s (err %v), want %s", key, run.Status, err, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func eventTypes(rows []enginedb.EngineHistory) []string {
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = row.EventType
	}
	return out
}

func checkContiguous(t *testing.T, rows []enginedb.EngineHistory) {
	t.Helper()
	for i, row := range rows {
		if row.SequenceNo != int32(i+1) {
			t.Fatalf("history sequence %d at index %d", row.SequenceNo, i)
		}
	}
}

func childRunID(t *testing.T, db *DB, parentRunID uuid.UUID) uuid.UUID {
	t.Helper()
	var id string
	if err := db.R.QueryRow(`SELECT current_child_run_id FROM engine_child_workflows WHERE parent_run_id = ?`, parentRunID.String()).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return uuid.MustParse(id)
}

var (
	wantParentEvents = []string{
		publichistory.EventWorkflowStarted,
		publichistory.EventActivityScheduled, publichistory.EventActivityCompleted,
		publichistory.EventChildWorkflowScheduled, publichistory.EventChildWorkflowStarted, publichistory.EventChildWorkflowCompleted,
		publichistory.EventWorkflowTimeRecorded, publichistory.EventTimerScheduled, publichistory.EventTimerFired,
		publichistory.EventSignalReceived,
		publichistory.EventActivityScheduled, publichistory.EventActivityCompleted,
		publichistory.EventWorkflowCompleted,
	}
	wantChildEvents = []string{
		publichistory.EventWorkflowStarted,
		publichistory.EventActivityScheduled, publichistory.EventActivityCompleted,
		publichistory.EventActivityScheduled, publichistory.EventActivityCompleted,
		publichistory.EventWorkflowCompleted,
	}
)

// TestOrderWorkflow runs the parent (activities, child workflow, timer,
// signal) end to end on SQLite and checks every history row.
func TestOrderWorkflow(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t, filepath.Join(t.TempDir(), "engine.db"))
	counter := &StepCounter{}
	e := newTestEngine(t, db, counter, 30*time.Second)
	startWorker(t, e, "w1")

	parentRunID, err := e.Start(ctx, "order-1", OrderWorkflow, Version, OrderInput{N: 1, SleepMS: 100, WaitSignal: true})
	if err != nil {
		t.Fatal(err)
	}
	waiting := waitStatus(t, e, "order-1", enginedb.EngineRunLifecycleStatusWaiting)
	for string(waiting.WaitingFor) == "" || !json.Valid(waiting.WaitingFor) || !containsKind(waiting.WaitingFor, "signal") {
		time.Sleep(5 * time.Millisecond)
		waiting = waitStatus(t, e, "order-1", enginedb.EngineRunLifecycleStatusWaiting)
	}
	if err := e.Signal(ctx, "order-1", "approval", Approval{By: "ops"}); err != nil {
		t.Fatal(err)
	}
	done := waitStatus(t, e, "order-1", enginedb.EngineRunLifecycleStatusCompleted)

	var result OrderResult
	if err := json.Unmarshal(done.Result, &result); err != nil {
		t.Fatal(err)
	}
	want := OrderResult{Reserved: "reserve-1", Shipped: []string{"pack-1", "label-1"}, Approved: "ops", Charged: "charge-1"}
	if fmt.Sprint(result) != fmt.Sprint(want) {
		t.Fatalf("result %+v, want %+v", result, want)
	}

	parentHistory, err := HistoryByRun(ctx, db.R, parentRunID)
	if err != nil {
		t.Fatal(err)
	}
	checkContiguous(t, parentHistory)
	if got := eventTypes(parentHistory); !slices.Equal(got, wantParentEvents) {
		t.Fatalf("parent history\n got %v\nwant %v", got, wantParentEvents)
	}
	childHistory, err := HistoryByRun(ctx, db.R, childRunID(t, db, parentRunID))
	if err != nil {
		t.Fatal(err)
	}
	checkContiguous(t, childHistory)
	if got := eventTypes(childHistory); !slices.Equal(got, wantChildEvents) {
		t.Fatalf("child history\n got %v\nwant %v", got, wantChildEvents)
	}
	for _, step := range []string{"reserve-1", "pack-1", "label-1", "charge-1"} {
		if n := counter.Count(step); n != 1 {
			t.Fatalf("%s ran %d times, want 1", step, n)
		}
	}
	var pendingInbox int
	if err := db.R.QueryRow(`SELECT COUNT(*) FROM engine_inbox WHERE status = 'pending'`).Scan(&pendingInbox); err != nil {
		t.Fatal(err)
	}
	if pendingInbox != 0 {
		t.Fatalf("%d inbox items still pending", pendingInbox)
	}
	if busy := db.Stats.Busy.Load(); busy != 0 {
		t.Fatalf("%d SQLITE_BUSY results", busy)
	}
}

func containsKind(waitingFor []byte, kind string) bool {
	var wait struct {
		Kind string `json:"kind"`
	}
	return json.Unmarshal(waitingFor, &wait) == nil && wait.Kind == kind
}

// TestCrashRecoveryReplay: worker A claims a run and an activity, then dies
// without a word. Worker B, on its own connection, takes both after their
// leases expire, replays the stored history and finishes the workflow.
func TestCrashRecoveryReplay(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "engine.db")
	dbA := openTestDB(t, path)
	dbB := openTestDB(t, path)
	counter := &StepCounter{}
	lease := 300 * time.Millisecond
	a := newTestEngine(t, dbA, counter, lease)
	b := newTestEngine(t, dbB, counter, lease)

	parentRunID, err := a.Start(ctx, "order-crash", OrderWorkflow, Version, OrderInput{N: 7})
	if err != nil {
		t.Fatal(err)
	}
	// A: first activation (schedules reserve), then claim reserve and run its
	// handler, and die before the completion commit.
	run, err := a.ClaimRun(ctx, "A")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Activate(ctx, &run, time.Now()); err != nil {
		t.Fatal(err)
	}
	task, err := a.ClaimActivity(ctx, "A")
	if err != nil {
		t.Fatal(err)
	}
	handler, ok := a.Acts.Get(task.ActivityType)
	if !ok {
		t.Fatal("handler missing")
	}
	if _, err := handler(ctx, task.Input); err != nil {
		t.Fatal(err)
	}

	// A crash inside a write transaction: the uncommitted history row must
	// never be seen.
	tx, err := dbA.W.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO engine_history (project_id, instance_id, run_id, sequence_no, event_type, payload, created_at)
		VALUES (?, ?, ?, 99, 'bogus', NULL, 0)`, run.ProjectID.String(), run.InstanceID.String(), run.ID.String()); err != nil {
		t.Fatal(err)
	}
	_ = tx.Rollback()
	_ = dbA.Close()

	// B before the lease ends: nothing to take.
	if _, err := b.ClaimActivity(ctx, "B"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("claim before lease expiry: %v", err)
	}
	time.Sleep(lease + 50*time.Millisecond)
	startWorker(t, b, "B")
	done := waitStatus(t, b, "order-crash", enginedb.EngineRunLifecycleStatusCompleted)

	var result OrderResult
	if err := json.Unmarshal(done.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Charged != "charge-7" || result.Reserved != "reserve-7" {
		t.Fatalf("result %+v", result)
	}
	if n := counter.Count("reserve-7"); n != 2 {
		t.Fatalf("reserve ran %d times, want 2 (at least once after a lost completion)", n)
	}
	historyRows, err := HistoryByRun(ctx, dbB.R, parentRunID)
	if err != nil {
		t.Fatal(err)
	}
	checkContiguous(t, historyRows)
	want := slices.DeleteFunc(slices.Clone(wantParentEvents), func(s string) bool {
		return s == publichistory.EventWorkflowTimeRecorded || s == publichistory.EventTimerScheduled ||
			s == publichistory.EventTimerFired || s == publichistory.EventSignalReceived
	})
	if got := eventTypes(historyRows); !slices.Equal(got, want) {
		t.Fatalf("history after recovery\n got %v\nwant %v", got, want)
	}
	var attempts int
	if err := dbB.R.QueryRow(`SELECT attempt_count FROM engine_activity_tasks WHERE run_id = ? AND activity_key = 'reserve'`, parentRunID.String()).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 {
		t.Fatalf("reserve attempt_count %d, want 2", attempts)
	}
}

// TestCrashBetweenClaimAndActivation: A claims the parent mid-workflow and
// dies; B replays the full stored history (activity outcome, child outcome)
// after the run lease expires.
func TestCrashBetweenClaimAndActivation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "engine.db")
	dbA := openTestDB(t, path)
	dbB := openTestDB(t, path)
	counter := &StepCounter{}
	lease := 300 * time.Millisecond
	a := newTestEngine(t, dbA, counter, lease)
	b := newTestEngine(t, dbB, counter, lease)

	parentRunID, err := a.Start(ctx, "order-mid", OrderWorkflow, Version, OrderInput{N: 9, WaitSignal: true})
	if err != nil {
		t.Fatal(err)
	}
	// Drive with A until the parent waits for the signal.
	stopA := startWorker(t, a, "A")
	waitStatus(t, a, "order-mid", enginedb.EngineRunLifecycleStatusWaiting)
	for {
		run, _ := a.RunStatus(ctx, "order-mid")
		if containsKind(run.WaitingFor, "signal") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Stop A, signal through B, and have a claimant die right after the claim.
	stopA()
	if err := b.Signal(ctx, "order-mid", "approval", Approval{By: "late"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.ClaimRun(ctx, "dead-worker"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(lease + 50*time.Millisecond)
	startWorker(t, b, "B")
	done := waitStatus(t, b, "order-mid", enginedb.EngineRunLifecycleStatusCompleted)
	var result OrderResult
	if err := json.Unmarshal(done.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Approved != "late" || result.Charged != "charge-9" || len(result.Shipped) != 2 {
		t.Fatalf("result %+v", result)
	}
	historyRows, err := HistoryByRun(ctx, dbB.R, parentRunID)
	if err != nil {
		t.Fatal(err)
	}
	checkContiguous(t, historyRows)
	want := slices.DeleteFunc(slices.Clone(wantParentEvents), func(s string) bool {
		return s == publichistory.EventWorkflowTimeRecorded || s == publichistory.EventTimerScheduled ||
			s == publichistory.EventTimerFired
	})
	if got := eventTypes(historyRows); !slices.Equal(got, want) {
		t.Fatalf("history\n got %v\nwant %v", got, want)
	}
	if done.AttemptCount < 2 {
		t.Fatalf("attempt_count %d: the dead claim was not counted", done.AttemptCount)
	}
}

// TestClaimIsExclusive: four handles (four write connections) on one file
// claim 400 runs; each run goes to exactly one claimant.
func TestClaimIsExclusive(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "engine.db")
	const runs, claimants = 400, 4
	seed := newTestEngine(t, openTestDB(t, path), nil, time.Minute)
	for i := range runs {
		if _, err := seed.Start(ctx, fmt.Sprintf("ping-%d", i), PingWorkflow, Version, nil); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	claimedBy := map[uuid.UUID]string{}
	var busy atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	for c := range claimants {
		e := newTestEngine(t, openTestDB(t, path), nil, time.Minute)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { busy.Add(e.DB.Stats.Busy.Load()) }()
			id := fmt.Sprintf("c%d", c)
			for {
				run, err := e.ClaimRun(ctx, id)
				if errors.Is(err, sql.ErrNoRows) {
					return
				}
				if err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				if prev, ok := claimedBy[run.ID]; ok {
					t.Errorf("run %s claimed by %s and %s", run.ID, prev, id)
				}
				claimedBy[run.ID] = id
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	if len(claimedBy) != runs {
		t.Fatalf("%d runs claimed, want %d", len(claimedBy), runs)
	}
	if busy.Load() != 0 {
		t.Fatalf("%d SQLITE_BUSY results", busy.Load())
	}
	t.Logf("%d claims by %d connections in %s (%.0f claims/s)", runs, claimants, elapsed, float64(runs)/elapsed.Seconds())
}

// TestHistoryAppendFencing: a second append at a taken sequence fails, so a
// stale activation cannot interleave history.
func TestHistoryAppendFencing(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t, filepath.Join(t.TempDir(), "engine.db"))
	e := newTestEngine(t, db, nil, time.Minute)
	runID, err := e.Start(ctx, "fence", PingWorkflow, Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	run, err := getRun(ctx, db.R, runID)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Write(ctx, func(tx *sql.Tx) error {
		_, err := e.appendHistory(ctx, tx, &run, 1, publichistory.EventWorkflowStarted, nil)
		return err
	})
	if !IsConstraint(err) {
		t.Fatalf("duplicate sequence append: %v, want a constraint error", err)
	}
	// A stale claimant's commit is rejected too.
	claimed, err := e.ClaimRun(ctx, "w1")
	if err != nil {
		t.Fatal(err)
	}
	stale := claimed
	other := "someone-else"
	stale.ClaimedBy = &other
	if err := e.Activate(ctx, &stale, time.Now()); !errors.Is(err, ErrStaleClaim) {
		t.Fatalf("stale activation: %v", err)
	}
}

// TestDataVersionWake: a watcher on one connection sees a commit made on
// another connection to the same file.
func TestDataVersionWake(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	path := filepath.Join(t.TempDir(), "engine.db")
	writer := newTestEngine(t, openTestDB(t, path), nil, time.Minute)
	watcherDB := openTestDB(t, path)
	waker := &Waker{}
	woke := waker.Subscribe()
	go func() { _ = waker.WatchDataVersion(ctx, watcherDB, 2*time.Millisecond, nil) }()
	time.Sleep(20 * time.Millisecond)
	select {
	case <-woke:
		t.Fatal("woke with no commit")
	default:
	}
	var samples []time.Duration
	for i := range 50 {
		start := time.Now()
		if _, err := writer.Start(ctx, fmt.Sprintf("wake-%d", i), PingWorkflow, Version, nil); err != nil {
			t.Fatal(err)
		}
		select {
		case <-woke:
			samples = append(samples, time.Since(start))
		case <-time.After(time.Second):
			t.Fatal("no wake within 1s")
		}
	}
	p50, p99, maxV := Percentiles(samples)
	t.Logf("commit-to-wake over %d commits: p50 %s p99 %s max %s", len(samples), p50, p99, maxV)
}

func TestSupervisorLock(t *testing.T) {
	path := LockPath(filepath.Join(t.TempDir(), "engine.db"))
	first, err := TryLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TryLock(path); !errors.Is(err, ErrLockHeld) {
		t.Fatalf("second lock: %v, want ErrLockHeld", err)
	}
	if err := first.Unlock(); err != nil {
		t.Fatal(err)
	}
	second, err := TryLock(path)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	_ = second.Unlock()
}
