package store_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/store"
	"github.com/continua-ai/continua/internal/store/pg"
	"github.com/continua-ai/continua/internal/testutil"
)

// aiNow is a time that both databases store exactly.
func aiNow() time.Time {
	return time.Now().UTC().Truncate(time.Microsecond)
}

// The Postgres store returns times in the local zone, so the tests compare them in UTC.

func utcThreads(threads []store.AIThread) []store.AIThread {
	for i := range threads {
		threads[i].CreatedAt, threads[i].UpdatedAt = threads[i].CreatedAt.UTC(), threads[i].UpdatedAt.UTC()
	}
	return threads
}

func utcRuns(runs ...store.AIRun) []store.AIRun {
	for i := range runs {
		runs[i].StartedAt = runs[i].StartedAt.UTC()
		if runs[i].FinishedAt != nil {
			finished := runs[i].FinishedAt.UTC()
			runs[i].FinishedAt = &finished
		}
	}
	return runs
}

func utcSteps(steps []store.AIStep) []store.AIStep {
	for i := range steps {
		steps[i].CreatedAt = steps[i].CreatedAt.UTC()
	}
	return steps
}

func createAIThread(t *testing.T, s store.Store, projectID uuid.UUID, scopeKind, scopeID string) store.AIThread {
	t.Helper()
	now := aiNow()
	thread := store.AIThread{
		ID: uuid.New(), ProjectID: projectID, ScopeKind: scopeKind, ScopeID: scopeID, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, s.CreateAIThread(context.Background(), &thread))
	return thread
}

func createAIRun(t *testing.T, s store.Store, threadID uuid.UUID, title string) store.AIRun {
	t.Helper()
	now := aiNow()
	run := store.AIRun{
		ID: uuid.New(), ThreadID: threadID, Mode: "fast", Status: "running", Provider: "anthropic", Model: "m", StartedAt: now,
	}
	first := store.AIStep{RunID: run.ID, Seq: 1, ThreadID: threadID, Kind: "user", Summary: title, CreatedAt: now}
	require.NoError(t, s.CreateAIRun(context.Background(), &run, title, &first))
	return run
}

func TestStores_AIThreadsAreListedByProjectAndScope(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	project, other := testutil.CreateProject(t, s), testutil.CreateProject(t, s)
	scope := store.BoundScope(project.ID)
	about := createAIThread(t, s, project.ID, "trace", "trace-1")
	general := createAIThread(t, s, project.ID, "project", "")
	createAIThread(t, s, other.ID, "project", "")

	threads, err := s.ListAIThreads(ctx, scope, store.AIThreadFilter{}, 10, 0)
	require.NoError(t, err)
	assert.Equal(t, []store.AIThread{general, about}, utcThreads(threads))

	threads, err = s.ListAIThreads(ctx, scope, store.AIThreadFilter{ScopeKind: "trace", ScopeID: "trace-1"}, 10, 0)
	require.NoError(t, err)
	assert.Equal(t, []store.AIThread{about}, utcThreads(threads))

	// A run makes its thread the last used one and names a thread without a title.
	createAIRun(t, s, about.ID, "Why did this fail?")
	createAIRun(t, s, about.ID, "And then?")
	threads, err = s.ListAIThreads(ctx, scope, store.AIThreadFilter{}, 1, 0)
	require.NoError(t, err)
	require.Len(t, threads, 1)
	assert.Equal(t, about.ID, threads[0].ID)
	assert.Equal(t, "Why did this fail?", threads[0].Title)
}

func TestStores_AIThreadsAndRunsStayInTheirProject(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	project, other := testutil.CreateProject(t, s), testutil.CreateProject(t, s)
	thread := createAIThread(t, s, project.ID, "project", "")
	run := createAIRun(t, s, thread.ID, "q")

	_, err := s.GetAIThread(ctx, store.BoundScope(other.ID), thread.ID)
	require.ErrorIs(t, err, store.ErrNotFound)
	_, err = s.GetAIRun(ctx, store.BoundScope(other.ID), run.ID)
	require.ErrorIs(t, err, store.ErrNotFound)
	require.ErrorIs(t, s.DeleteAIThread(ctx, store.BoundScope(other.ID), thread.ID), store.ErrNotFound)

	got, err := s.GetAIRun(ctx, store.BoundScope(project.ID), run.ID)
	require.NoError(t, err)
	assert.Equal(t, []store.AIRun{run}, utcRuns(got))
}

// A thread can go away between the check of a request and its run.
func TestStores_CreateAIRunNeedsItsThread(t *testing.T) {
	s := testutil.NewStore(t)
	now := aiNow()
	run := store.AIRun{ID: uuid.New(), ThreadID: uuid.New(), Mode: "fast", Status: "running", StartedAt: now}
	first := store.AIStep{RunID: run.ID, Seq: 1, ThreadID: run.ThreadID, Kind: "user", Summary: "Why?", CreatedAt: now}
	require.ErrorIs(t, s.CreateAIRun(context.Background(), &run, "Why?", &first), store.ErrNotFound)
}

func TestStores_SaveAIRunStoresTheRunItsStepsAndTheUsage(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	project := testutil.CreateProject(t, s)
	thread := createAIThread(t, s, project.ID, "project", "")
	run := createAIRun(t, s, thread.ID, "q")
	day := testutil.UniqueID("day")
	now := aiNow()
	ms := int64(12)
	step := store.AIStep{
		RunID: run.ID, Seq: 2, ThreadID: thread.ID, Kind: "tool", Tool: "get_trace", Args: json.RawMessage(`{"id":"x"}`),
		Result: json.RawMessage(`{"text":"a\u0000b"}`), Summary: "1 trace", EntityIDs: json.RawMessage(`[{"kind":"trace"}]`),
		Data: json.RawMessage(`{"start":1}`), DurationMS: &ms, CreatedAt: now,
	}
	run.InputTokens, run.OutputTokens, run.ToolCalls, run.BadCitations, run.EgressBytes = 100, 20, 1, 2, 300

	usage := &store.AIUsage{Day: day, Provider: "anthropic", Model: "m", InputTokens: 100, OutputTokens: 20}
	require.NoError(t, s.SaveAIRun(ctx, &run, usage, step))
	run.Status, run.Error, run.FinishedAt = "failed", "boom", &now
	require.NoError(t, s.SaveAIRun(ctx, &run, usage))

	runs, err := s.ListAIRuns(ctx, thread.ID)
	require.NoError(t, err)
	assert.Equal(t, []store.AIRun{run}, utcRuns(runs...))
	tokens, err := s.AITokensOn(ctx, day)
	require.NoError(t, err)
	assert.Equal(t, int64(240), tokens)

	result, err := s.GetAIStepResult(ctx, store.BoundScope(project.ID), run.ID, 2)
	require.NoError(t, err)
	assert.JSONEq(t, `{"text":"a\u0000b"}`, string(result))
	_, err = s.GetAIStepResult(ctx, store.BoundScope(project.ID), run.ID, 1)
	require.ErrorIs(t, err, store.ErrNotFound, "the question has no result")
	_, err = s.GetAIStepResult(ctx, store.BoundScope(testutil.CreateProject(t, s).ID), run.ID, 2)
	require.ErrorIs(t, err, store.ErrNotFound, "another project")

	step.Result = nil
	steps, err := s.ListAIStepsAfter(ctx, run.ID, 1, 10)
	require.NoError(t, err)
	assert.Equal(t, []store.AIStep{step}, utcSteps(steps))
	steps, err = s.ListAIThreadSteps(ctx, thread.ID)
	require.NoError(t, err)
	assert.Len(t, steps, 2)

	// The run has ended, so nothing more is written to it.
	step.Seq = 3
	require.ErrorIs(t, s.SaveAIRun(ctx, &run, nil, step), store.ErrNotFound)

	require.NoError(t, s.DeleteAIThread(ctx, store.BoundScope(project.ID), thread.ID))
	steps, err = s.ListAIStepsAfter(ctx, run.ID, 0, 10)
	require.NoError(t, err)
	assert.Empty(t, steps)
}

func TestStores_InterruptAIRunsEndsTheRunningRunsOfTheProject(t *testing.T) {
	s := testutil.NewStore(t)
	ctx := context.Background()
	project, other := testutil.CreateProject(t, s), testutil.CreateProject(t, s)
	thread := createAIThread(t, s, project.ID, "project", "")
	done, running := createAIRun(t, s, thread.ID, "q"), createAIRun(t, s, thread.ID, "q")
	now := aiNow()
	done.Status, done.FinishedAt = "done", &now
	require.NoError(t, s.SaveAIRun(ctx, &done, nil))
	elsewhere := createAIRun(t, s, createAIThread(t, s, other.ID, "project", "").ID, "q")

	require.NoError(t, s.InterruptAIRuns(ctx, store.BoundScope(project.ID), now, json.RawMessage(`{"status":"interrupted"}`)))

	runs, err := s.ListAIRuns(ctx, thread.ID)
	require.NoError(t, err)
	running.Status, running.FinishedAt = "interrupted", &now
	assert.ElementsMatch(t, []store.AIRun{done, running}, utcRuns(runs...))
	steps, err := s.ListAIStepsAfter(ctx, running.ID, 1, 10)
	require.NoError(t, err)
	assert.Equal(t, []store.AIStep{{
		RunID: running.ID, Seq: 2, ThreadID: thread.ID, Kind: "finish", Data: json.RawMessage(`{"status":"interrupted"}`), CreatedAt: now,
	}}, utcSteps(steps))
	got, err := s.GetAIRun(ctx, store.BoundScope(other.ID), elsewhere.ID)
	require.NoError(t, err)
	assert.Equal(t, "running", got.Status)
}

// A run stores what it read while the trace goes. Each waits for the other's end, and
// neither fails with a deadlock.
func TestStores_AIRunsAndDeletesOfTheirTracesDoNotDeadlock(t *testing.T) {
	s, exec := testutil.NewStoreAndExec(t)
	if _, ok := s.(*pg.Store); !ok {
		t.Skip("SQLite has one write lock, so two transactions cannot wait for each other")
	}
	ctx := context.Background()
	project := testutil.CreateProject(t, s)
	for range 60 {
		trace := testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: project.ID, TraceID: testutil.UniqueID("trace"), Status: "completed", StartTime: &t0,
		}).ID
		thread := createAIThread(t, s, project.ID, "trace", trace.String())
		run := createAIRun(t, s, thread.ID, "q")
		saved := make(chan error)
		go func() {
			var err error
			for seq := int64(2); err == nil; seq++ {
				err = s.SaveAIRun(ctx, &run, nil, store.AIStep{
					RunID: run.ID, Seq: seq, ThreadID: thread.ID, Kind: "tool", CreatedAt: aiNow(), SourceIDs: []uuid.UUID{trace, uuid.New()},
				})
			}
			saved <- err
		}()
		exec("DELETE FROM traces WHERE id = $1", trace.String())
		require.ErrorIs(t, <-saved, store.ErrNotFound)
	}
}

// The steps and the answers of a thread can quote payload text, so a thread goes with the
// trace or session that it is about, and with each one that it read.
func TestStores_AIThreadsGoWithTheTracesAndSessionsTheyRead(t *testing.T) {
	s, exec := testutil.NewStoreAndExec(t)
	ctx := context.Background()
	project := testutil.CreateProject(t, s)
	trace := func() uuid.UUID {
		return testutil.UpsertTrace(t, s, &store.UpsertTraceParams{
			ProjectID: project.ID, TraceID: testutil.UniqueID("trace"), Status: "completed", StartTime: &t0,
		}).ID
	}
	session := testutil.UpsertSession(t, s, project.ID, testutil.UniqueID("session"), store.SessionContextParams{}).ID
	about, read, other := trace(), trace(), trace()

	reads := func(sources ...uuid.UUID) store.AIThread {
		thread := createAIThread(t, s, project.ID, "project", "")
		run := createAIRun(t, s, thread.ID, "q")
		now := aiNow()
		step := store.AIStep{
			RunID: run.ID, Seq: 2, ThreadID: thread.ID, Kind: "tool", Tool: "get_trace",
			Result: json.RawMessage(`{"input":"payload"}`), CreatedAt: now, SourceIDs: sources,
		}
		again := step
		again.Seq = 3
		require.NoError(t, s.SaveAIRun(ctx, &run, nil, step, again))
		return thread
	}
	aboutTrace := createAIThread(t, s, project.ID, "trace", about.String())
	readTraces, readSession, readOther := reads(read, other), reads(session), reads(other)

	left := func() []uuid.UUID {
		threads, err := s.ListAIThreads(ctx, store.BoundScope(project.ID), store.AIThreadFilter{}, 10, 0)
		require.NoError(t, err)
		ids := make([]uuid.UUID, len(threads))
		for i := range threads {
			ids[i] = threads[i].ID
		}
		return ids
	}
	require.ElementsMatch(t, []uuid.UUID{aboutTrace.ID, readTraces.ID, readSession.ID, readOther.ID}, left())
	exec("DELETE FROM traces WHERE id = $1", about.String())
	assert.ElementsMatch(t, []uuid.UUID{readTraces.ID, readSession.ID, readOther.ID}, left())
	exec("DELETE FROM traces WHERE id = $1", read.String())
	assert.ElementsMatch(t, []uuid.UUID{readSession.ID, readOther.ID}, left())
	exec("DELETE FROM sessions WHERE id = $1", session.String())
	assert.Equal(t, []uuid.UUID{readOther.ID}, left())
	if _, ok := s.(*pg.Store); ok {
		// Engine retention, which only Postgres has, keeps the trace without its detail.
		exec("UPDATE traces SET engine_projection_state = 'summary_only' WHERE id = $1", other.String())
	} else {
		// Only SQLite has engine v2. The thread about a run has no tool call yet.
		run := testutil.CreateRun(t, testutil.Journal(s), &journal.Run{
			ProjectID: project.ID, TraceID: other, Origin: journal.RunOriginSDK, Name: "run",
			Status: journal.RunStatusOpen, Mode: journal.RunModeLive,
		})
		aboutRun := createAIThread(t, s, project.ID, "run", run.ID.String())
		assert.ElementsMatch(t, []uuid.UUID{readOther.ID, aboutRun.ID}, left())
		exec("DELETE FROM traces WHERE id = $1", other.String())
	}
	assert.Empty(t, left())
	steps, err := s.ListAIThreadSteps(ctx, readTraces.ID)
	require.NoError(t, err)
	assert.Empty(t, steps)
}
