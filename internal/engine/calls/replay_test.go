package calls_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/calls"
	"github.com/continua-ai/continua/internal/engine/journal"
)

// record makes the call in the fixture's run, runs it and completes it with the result.
func (f *fixture) record(t *testing.T, c *calls.Call, result string) journal.Step {
	t.Helper()
	answer := f.begin(t, c)
	require.Equal(t, calls.ActionExecute, answer.Action)
	return f.complete(t, &answer, c.ClientCallID, result)
}

// replay makes a new run that replays the fixture's run through the step through (all of
// them for 0), and makes it the fixture's run. The fork API (#592) is the one that makes it
// later.
func (f *fixture) replay(t *testing.T, through int64) journal.Run {
	t.Helper()
	source := f.run
	run, err := calls.CreateRun(context.Background(), f.engine, f.newRun(), nil)
	require.NoError(t, err)
	throughSeq := "NULL"
	if through > 0 {
		throughSeq = fmt.Sprint(through)
	}
	f.exec(t, fmt.Sprintf(`UPDATE engine_runs SET mode = 'replay', source_run_id = '%s', replay_through_seq = %s
		WHERE id = '%s'`, source.ID, throughSeq, run.ID))
	f.run = run
	return source
}

// gate returns the gate that the answer waits on, as the inbox shows it.
func (f *fixture) gateOf(t *testing.T, answer *calls.Answer) journal.Gate {
	t.Helper()
	require.Equal(t, calls.ActionWait, answer.Action)
	reads, err := f.engine.Journal(context.Background())
	require.NoError(t, err)
	g, err := reads.GetGate(context.Background(), f.project, answer.Gate.ID)
	require.NoError(t, err)
	return g
}

func TestAReplayServesTheRecordedResults(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	first := f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.record(t, recorder.mergeCall(`{"pr": 2}`), `{"merged": 2}`)
	third := f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 3}`)
	source := f.replay(t, 0)

	agent := f.attach(t, "agent")
	for _, want := range []struct {
		args, result string
		seq          int64
	}{
		{`{"pr": 1}`, `{"merged": 1}`, first.Seq},
		{`{"pr": 1}`, `{"merged": 3}`, third.Seq},
		{`{"pr": 2}`, `{"merged": 2}`, 2},
	} {
		answer := f.begin(t, agent.mergeCall(want.args))
		require.Equal(t, calls.ActionReplay, answer.Action, want.args)
		assert.JSONEq(t, want.result, string(answer.Value))
		assert.Equal(t, journal.StepStatusReplayed, answer.Step.Status)
		assert.Equal(t, source.ID, *answer.Step.SourceRunID)
		assert.Equal(t, want.seq, *answer.Step.SourceSeq)
		assert.False(t, answer.Step.Resumed)
		assert.Zero(t, answer.Step.Attempt)
	}

	// Each recorded step is consumed: an equal call is an extra call, the fork frontier.
	extra := agent.mergeCall(`{"pr": 1}`)
	answer := f.begin(t, extra)
	require.Equal(t, calls.ActionExecute, answer.Action)
	assert.False(t, answer.Step.Diverged)
	f.complete(t, &answer, extra.ClientCallID, `{"merged": 4}`)

	spans := f.spans(t)
	require.Len(t, spans, 4)
	for _, span := range spans[:3] {
		assert.Equal(t, "completed", span.Status)
		assert.NotNil(t, span.EndTime)
		assert.True(t, span.HasOutput)
	}
}

func TestAReplayedResultOfAnotherPassIsResumed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.replay(t, 0)

	first := f.attach(t, "first")
	replayed := f.begin(t, first.mergeCall(`{"pr": 1}`))
	require.Equal(t, calls.ActionReplay, replayed.Action)
	first.die()

	// A new pass of the replay run resumes its steps, as in a live run: the recorded result
	// that the first pass got, and not a new call.
	second := f.attach(t, "second")
	answer := f.begin(t, second.mergeCall(`{"pr": 1}`))
	require.Equal(t, calls.ActionReplay, answer.Action)
	assert.Equal(t, replayed.Step.Seq, answer.Step.Seq)
	assert.True(t, answer.Step.Resumed)
	assert.JSONEq(t, `{"merged": 1}`, string(answer.Value))
}

func TestChangedArgumentsOfAWriteOpenADivergenceGate(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	recorded := f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.record(t, recorder.mergeCall(`{"pr": 2}`), `{"merged": 2}`)
	f.replay(t, 0)

	agent := f.attach(t, "agent")
	c := agent.mergeCall(`{"pr": 9}`)
	answer := f.begin(t, c)
	gate := f.gateOf(t, &answer)
	assert.Equal(t, journal.GateKindDivergence, gate.Kind)
	assert.Equal(t, journal.GateStatusPending, gate.Status)
	assert.Equal(t, []int64{recorded.Seq, 2}, gate.Candidates)
	assert.Equal(t, f.run.ID, gate.RunID)
	assert.Equal(t, f.run.ID, gate.OriginRunID)
	assert.Equal(t, answer.Step.Seq, gate.Seq)
	assert.Equal(t, answer.Step.ArgsHash, gate.ArgsHash)
	assert.Equal(t, journal.GateTimeoutDeny, gate.OnTimeout)
	assert.Equal(t, journal.StepStatusAwaitingGate, answer.Step.Status)
	assert.Equal(t, gate.ID, *answer.Step.GateID)
	assert.True(t, answer.Step.Diverged)
	assert.Nil(t, answer.Value)

	// The begin again waits on the same gate, and makes nothing new.
	again := f.begin(t, c)
	assert.Equal(t, calls.ActionWait, again.Action)
	assert.Equal(t, gate.ID, again.Gate.ID)
	assert.Len(t, f.detail(t).Steps, 1)
	assert.Len(t, f.detail(t).Gates, 1)

	// A gate does not consume a recorded step: the call with the recorded arguments gets it.
	hit := f.begin(t, agent.mergeCall(`{"pr": 1}`))
	assert.Equal(t, calls.ActionReplay, hit.Action)
}

func TestAMissOfAReplay(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		call func(*agent) *calls.Call
		// want is the action: wait for a divergence gate with no candidates, or execute as
		// a diverged step.
		want calls.Action
	}{
		{
			name: "an unknown tool waits",
			call: func(a *agent) *calls.Call {
				c := a.mergeCall(`{"pr": 1}`)
				tool := "close"
				c.Tool = &tool
				return c
			},
			want: calls.ActionWait,
		},
		{
			name: "a step with other arguments waits",
			call: func(a *agent) *calls.Call { return a.stepCall("refund", `{"amount": 9}`) },
			want: calls.ActionWait,
		},
		{
			name: "a read runs",
			call: func(a *agent) *calls.Call { return a.readCall(`{"q": "other"}`) },
			want: calls.ActionExecute,
		},
		{
			name: "a model call runs",
			call: func(a *agent) *calls.Call {
				c := a.mergeCall(`{"messages": ["other"]}`)
				c.Kind, c.Server, c.Tool = journal.StepKindModel, nil, nil
				return c
			},
			want: calls.ActionExecute,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			recorder := f.attach(t, "recorder")
			f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
			f.record(t, recorder.readCall(`{"q": "x"}`), `{"hits": 1}`)
			f.record(t, recorder.stepCall("refund", `{"amount": 1}`), `{"refunded": 1}`)
			f.replay(t, 0)

			answer := f.begin(t, tt.call(f.attach(t, "agent")))
			require.Equal(t, tt.want, answer.Action)
			assert.True(t, answer.Step.Diverged)
			if tt.want == calls.ActionWait {
				gate := f.gateOf(t, &answer)
				assert.Equal(t, journal.GateKindDivergence, gate.Kind)
				if answer.Step.StepName != nil {
					assert.Equal(t, []int64{3}, gate.Candidates, "the step of the name")
				} else {
					assert.Empty(t, gate.Candidates)
				}
			}
		})
	}
}

func TestTheReplaySetEndsAtThroughSeq(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.record(t, recorder.mergeCall(`{"pr": 2}`), `{"merged": 2}`)
	f.replay(t, 1)

	agent := f.attach(t, "agent")
	// Step 2 is not in the set, which has step 1 left.
	assert.Equal(t, calls.ActionWait, f.begin(t, agent.mergeCall(`{"pr": 2}`)).Action)
	assert.Equal(t, calls.ActionReplay, f.begin(t, agent.mergeCall(`{"pr": 1}`)).Action)
	// The set is used up: from here the fork runs live.
	assert.Equal(t, calls.ActionExecute, f.begin(t, agent.mergeCall(`{"pr": 2}`)).Action)
}

func TestARecordedErrorIsReplayed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	c := recorder.mergeCall(`{"pr": 1}`)
	answer := f.begin(t, c)
	refused := "the branch is protected"
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Error: &refused})
	require.NoError(t, err)
	f.replay(t, 0)

	replayed := f.begin(t, f.attach(t, "agent").mergeCall(`{"pr": 1}`))
	assert.Equal(t, calls.ActionDeny, replayed.Action)
	assert.Equal(t, refused, replayed.Reason)
	assert.Equal(t, journal.StepStatusFailed, replayed.Step.Status)
	assert.Equal(t, answer.Step.Seq, *replayed.Step.SourceSeq)
}

func TestAWriteInDoubtKeepsTheReplaySetOpen(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	c := recorder.mergeCall(`{"pr": 2}`)
	answer := f.begin(t, c)
	lost := "the upstream died"
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Error: &lost, OutcomeUnknown: true})
	require.NoError(t, err)
	f.replay(t, 0)

	agent := f.attach(t, "agent")
	assert.Equal(t, calls.ActionReplay, f.begin(t, agent.mergeCall(`{"pr": 1}`)).Action)
	// The write in doubt may have run in the source, so neither it nor another write runs.
	for _, args := range []string{`{"pr": 2}`, `{"pr": 3}`} {
		assert.Equal(t, calls.ActionWait, f.begin(t, agent.mergeCall(args)).Action, args)
	}
}

func TestAMissingCallNeedsNoAction(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.record(t, recorder.mergeCall(`{"pr": 2}`), `{"merged": 2}`)
	f.replay(t, 0)

	assert.Equal(t, calls.ActionReplay, f.begin(t, f.attach(t, "agent").mergeCall(`{"pr": 1}`)).Action)
	run, err := calls.EndRun(context.Background(), f.engine, f.project, f.run.ID,
		&calls.RunEnd{Status: journal.RunStatusCompleted})
	require.NoError(t, err)
	assert.Equal(t, journal.RunStatusCompleted, run.Status)
	assert.Empty(t, f.detail(t).Gates)
}

func TestAReplayOfADeletedRunNeverRunsAWrite(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	source := f.replay(t, 0)
	agent := f.attach(t, "agent")
	replayed := f.begin(t, agent.mergeCall(`{"pr": 1}`))
	require.Equal(t, calls.ActionReplay, replayed.Action)

	// Trace retention deletes the source run with its trace.
	f.exec(t, fmt.Sprintf(`DELETE FROM traces WHERE id = '%s'`, source.TraceID))
	assert.Nil(t, f.detail(t).SourceRunID)

	// The replay set is unknown now: no write runs, not even one that the source made, and not
	// after the calls that the run replayed.
	for _, args := range []string{`{"pr": 1}`, `{"pr": 2}`} {
		answer := f.begin(t, agent.mergeCall(args))
		gate := f.gateOf(t, &answer)
		assert.Equal(t, journal.GateKindDivergence, gate.Kind, args)
		assert.Empty(t, gate.Candidates, args)
	}
	// A read runs.
	assert.Equal(t, calls.ActionExecute, f.begin(t, agent.readCall(`{"q": "x"}`)).Action)
	// The step that replayed a result keeps it.
	again := f.begin(t, agent.mergeCall(`{"pr": 1}`))
	assert.Equal(t, calls.ActionWait, again.Action)
	assert.Equal(t, journal.StepStatusReplayed, f.detail(t).Steps[0].Status)
}

func TestARunThatWentLiveMatchesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	f.record(t, recorder.mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.replay(t, 0)
	f.exec(t, fmt.Sprintf(`UPDATE engine_runs SET replay_released = 1 WHERE id = '%s'`, f.run.ID))

	answer := f.begin(t, f.attach(t, "agent").mergeCall(`{"pr": 1}`))
	assert.Equal(t, calls.ActionExecute, answer.Action)
	assert.False(t, answer.Step.Diverged)
}

func TestIgnoredArgumentsMatch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	require.NoError(t, f.engine.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.PutPolicy(ctx, json.RawMessage(`{"version": 1, "servers": {"github": {"tools": [
			{"match": "get_*|merge", "ignore_args": ["$.request_id", "$.labels[1]"]},
			{"match": "*", "ignore_args": ["$.pr"]}
		]}}}`))
		return err
	}))
	recorder := f.attach(t, "recorder")
	recorded := f.record(t, recorder.mergeCall(`{"pr": 1, "request_id": "a", "labels": ["x", "t1"]}`), `{"merged": 1}`)
	f.replay(t, 0)

	agent := f.attach(t, "agent")
	// The first rule that names the tool decides: "*" does not, for merge.
	miss := agent.mergeCall(`{"pr": 2, "request_id": "a", "labels": ["x", "t1"]}`)
	assert.Equal(t, calls.ActionWait, f.begin(t, miss).Action)
	answer := f.begin(t, agent.mergeCall(`{"pr": 1, "request_id": "b", "labels": ["x", "t2"]}`))
	require.Equal(t, calls.ActionReplay, answer.Action)
	assert.Equal(t, recorded.Seq, *answer.Step.SourceSeq)
	assert.Equal(t, *recorded.ArgsHash, *answer.Step.ArgsHash)
	assert.Equal(t, recorded.StepKey, answer.Step.StepKey)
}

func TestAnInvalidPolicyFailsTheCall(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	require.NoError(t, f.engine.WithTx(context.Background(), func(ctx context.Context, tx *journal.Tx) error {
		_, err := tx.PutPolicy(ctx, json.RawMessage(`{"servers": {"github": {"tools": [{"match": "merge", "ignore_args": ["request_id"]}]}}}`))
		return err
	}))
	_, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, f.attach(t, "agent").mergeCall(`{}`))
	assert.ErrorIs(t, err, calls.ErrInvalidPolicy)
	assert.Empty(t, f.detail(t).Steps)
}

// replayCases is the number of programs of the replay property test.
const replayCases = 200

// replayItem is one call of a random program: a write of the tool merge or close, a read, or
// a write of the SDK step refund.
type replayItem struct{ kind, args string }

func (it replayItem) call(a *agent) *calls.Call {
	switch it.kind {
	case "read":
		return a.readCall(it.args)
	case "refund":
		return a.stepCall("refund", it.args)
	}
	c := a.mergeCall(it.args)
	c.Tool = &it.kind
	return c
}

func (it replayItem) write() bool { return it.kind != "read" }

// toyUpstream counts the calls that went upstream.
type toyUpstream struct{ writes, reads int }

// run sends the call upstream when continua says so, and completes it. A failed call has no
// result. It returns the answer of the begin.
func (u *toyUpstream) run(t *testing.T, f *fixture, it replayItem, c *calls.Call, result string, failed bool) calls.Answer {
	t.Helper()
	answer := f.begin(t, c)
	if answer.Action != calls.ActionExecute {
		return answer
	}
	if it.write() {
		u.writes++
	} else {
		u.reads++
	}
	completion := &calls.Completion{ClientCallID: c.ClientCallID, Result: json.RawMessage(result)}
	if failed {
		completion = &calls.Completion{ClientCallID: c.ClientCallID, Error: &result}
	}
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq, completion)
	require.NoError(t, err)
	return answer
}

// TestAReplayRunsNoWriteWithoutADecision records random programs, then replays each with
// random changes: other order, other arguments, other tools, calls left out and calls added,
// a replay set that ends early, and a source run that is deleted. Nobody decides a gate. While
// the replay set has a step left, no write reaches the toy upstream, and each recorded outcome
// is served at most once, to an equal call.
func TestAReplayRunsNoWriteWithoutADecision(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.exec(t, "PRAGMA synchronous = OFF") // no power cuts here
	kinds := []string{"merge", "close", "read", "refund"}
	var guardedWrites, frontierWrites, hits, gates int
	for seed := range uint64(replayCases) {
		random := rand.New(rand.NewPCG(seed, 590))
		item := func() replayItem {
			return replayItem{kinds[random.IntN(len(kinds))], fmt.Sprintf(`{"n": %d}`, random.IntN(3))}
		}
		run, err := calls.CreateRun(context.Background(), f.engine, f.newRun(), nil)
		require.NoError(t, err)
		f.run = run

		// The recording: what each item got, by item, oldest first.
		var recorder toyUpstream
		program := make([]replayItem, 1+random.IntN(8))
		type outcome struct {
			seq    int64
			result string
			failed bool
		}
		recorded := map[replayItem][]outcome{}
		recordingAgent := f.attach(t, fmt.Sprintf("recorder-%d", seed))
		for i := range program {
			program[i] = item()
			result, failed := fmt.Sprintf(`{"seed": %d, "item": %d}`, seed, i), program[i].write() && random.IntN(10) == 0
			answer := recorder.run(t, f, program[i], program[i].call(recordingAgent), result, failed)
			require.Equal(t, calls.ActionExecute, answer.Action)
			recorded[program[i]] = append(recorded[program[i]], outcome{answer.Step.Seq, result, failed})
		}

		through := int64(0)
		if random.IntN(2) == 0 {
			through = 1 + random.Int64N(int64(len(program)))
		}
		source := f.replay(t, through)
		left := 0 // the steps of the set that no call consumed
		for it, outcomes := range recorded {
			outcomes = slices.DeleteFunc(outcomes, func(o outcome) bool { return through > 0 && o.seq > through })
			recorded[it] = outcomes
			left += len(outcomes)
		}
		deleted := random.IntN(10) == 0
		if deleted {
			f.exec(t, fmt.Sprintf(`DELETE FROM traces WHERE id = '%s'`, source.TraceID))
		}

		replayed := slices.Clone(program)
		if random.IntN(2) == 0 {
			random.Shuffle(len(replayed), func(i, j int) { replayed[i], replayed[j] = replayed[j], replayed[i] })
		}
		for i := range replayed {
			switch random.IntN(5) {
			case 0:
				replayed[i] = item() // other arguments or another tool
			case 1:
				replayed[i].kind = "delete" // a tool that the source never called
			}
		}
		replayed = replayed[:random.IntN(len(replayed)+1)] // missing calls
		for range random.IntN(4) {
			replayed = append(replayed, item()) // extra calls
		}

		var upstream toyUpstream
		agent := f.attach(t, fmt.Sprintf("agent-%d", seed))
		for _, it := range replayed {
			guarded := deleted || left > 0
			writesBefore := upstream.writes
			answer := upstream.run(t, f, it, it.call(agent), `{"live": true}`, false)
			outcomes := recorded[it]
			if !deleted && len(outcomes) > 0 {
				// A hit: the oldest outcome of an equal call, and nothing upstream.
				want := outcomes[0]
				recorded[it], left = outcomes[1:], left-1
				hits++
				require.Equal(t, want.seq, *answer.Step.SourceSeq, "seed %d", seed)
				if want.failed {
					require.Equal(t, calls.ActionDeny, answer.Action, "seed %d", seed)
					require.Equal(t, want.result, answer.Reason, "seed %d", seed)
				} else {
					require.Equal(t, calls.ActionReplay, answer.Action, "seed %d", seed)
					require.JSONEq(t, want.result, string(answer.Value), "seed %d", seed)
				}
				continue
			}
			require.Nil(t, answer.Step.SourceSeq, "seed %d", seed)
			switch {
			case guarded && it.write():
				require.Equal(t, calls.ActionWait, answer.Action, "seed %d", seed)
				gates++
			case guarded:
				require.Equal(t, calls.ActionExecute, answer.Action, "seed %d: a read runs", seed)
			default:
				require.Equal(t, calls.ActionExecute, answer.Action, "seed %d: the fork frontier", seed)
			}
			if guarded {
				guardedWrites += upstream.writes - writesBefore
			} else {
				frontierWrites += upstream.writes - writesBefore
			}
		}
		pending := journal.GateStatusPending
		reads, err := f.engine.Journal(context.Background())
		require.NoError(t, err)
		list, err := reads.ListGates(context.Background(), journal.GateFilter{
			ProjectID: f.project, Status: &pending, RunID: &f.run.ID, Limit: 100,
		})
		require.NoError(t, err)
		for _, g := range list.Gates {
			require.Nil(t, g.Decision)
			require.Equal(t, journal.GateKindDivergence, g.Kind)
		}
	}
	assert.Zero(t, guardedWrites, "writes that reached the upstream with no decision while the replay set had steps")
	// The cases cover every branch.
	t.Logf("hits %d, gates %d, writes at the fork frontier %d", hits, gates, frontierWrites)
	assert.Positive(t, hits)
	assert.Positive(t, gates)
	assert.Positive(t, frontierWrites)
}

func TestAReplayListsTheToolsOfItsSource(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	require.NoError(t, calls.PutToolCatalog(ctx, f.engine, f.project, f.run.ID, "github", json.RawMessage(`{"tools":["merge"]}`)))
	get := func(server string) (string, error) {
		catalog, err := calls.ToolCatalog(ctx, f.engine, f.project, f.run.ID, server, true)
		return string(catalog), err
	}
	_, err := get("github")
	require.ErrorIs(t, err, journal.ErrNotFound, "a live run does not replay")

	source := f.replay(t, 0)
	require.NoError(t, calls.PutToolCatalog(ctx, f.engine, f.project, f.run.ID, "github", json.RawMessage(`{"tools":["new"]}`)))
	catalog, err := get("github")
	require.NoError(t, err)
	assert.JSONEq(t, `{"tools":["merge"]}`, catalog)
	_, err = get("slack")
	require.ErrorIs(t, err, journal.ErrNotFound, "no snapshot of the server")
	_, err = calls.ToolCatalog(ctx, f.engine, uuid.New(), f.run.ID, "github", true)
	require.ErrorIs(t, err, journal.ErrNotFound, "another project")

	f.exec(t, fmt.Sprintf(`UPDATE engine_runs SET replay_released = 1 WHERE id = '%s'`, f.run.ID))
	_, err = get("github")
	require.ErrorIs(t, err, journal.ErrNotFound, "a run that went live")
	f.exec(t, fmt.Sprintf(`UPDATE engine_runs SET replay_released = 0 WHERE id = '%s'`, f.run.ID))
	f.exec(t, fmt.Sprintf(`DELETE FROM traces WHERE id = '%s'`, source.TraceID))
	_, err = get("github")
	require.ErrorIs(t, err, journal.ErrNotFound, "a deleted source")
}
