package calls_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
)

// sdk is an SDK pass over the fixture's run.
type sdk struct {
	*agent
	key string
}

func (f *fixture) sdk(id string) *sdk {
	return &sdk{agent: &agent{f: f, id: id, occurrence: make(map[string]int64)}, key: "ticket-1"}
}

func (s *sdk) register() error {
	_, err := calls.RegisterExecutor(context.Background(), s.f.engine, s.f.project, &journal.Executor{
		ID: s.id, Kind: journal.ExecutorKindSDK, Cwd: "/work", RunID: &s.f.run.ID,
		ClientInfo: &journal.ClientInfo{Name: "agent", Key: s.key},
	})
	return err
}

func (s *sdk) attach(t *testing.T) {
	t.Helper()
	detach, err := s.f.engine.Attach(context.Background(), s.id)
	require.NoError(t, err)
	t.Cleanup(detach)
	s.die = detach
}

func (s *sdk) begin(c *calls.Call) error {
	_, err := calls.Begin(context.Background(), s.f.engine, s.f.project, s.f.run.ID, c)
	return err
}

// A call of an SDK program that waits when its run ends waits for nothing: no later run can take its
// gate over, so the gate leaves the inbox. The gate of an MCP call stays for an equal call.
func TestTheEndOfARunEndsTheWaitsOfItsProgram(t *testing.T) {
	t.Parallel()
	for _, status := range []journal.RunStatus{journal.RunStatusCompleted, journal.RunStatusFailed} {
		t.Run(string(status), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, `{"defaults": {"verdict": "require_approval"}}`)
			program := f.sdk("program")
			require.NoError(t, program.register())
			program.attach(t)
			pay, mail := "pay", "mail"
			waits, gaveUp := program.stepCall(pay, `{}`), program.stepCall(mail, `{}`)
			waits.Kind, waits.Tool, gaveUp.Kind, gaveUp.Tool = journal.StepKindTool, &pay, journal.StepKindTool, &mail
			f.begin(t, waits)
			left := f.begin(t, gaveUp)
			_, err := calls.Abandon(ctx, f.engine, f.project, f.run.ID, left.Step.Seq, gaveUp.ClientCallID, nil)
			require.NoError(t, err)
			f.begin(t, merge(f.attach(t, "shim")))
			book := "book"
			decided := program.stepCall(book, `{}`)
			decided.Kind, decided.Tool = journal.StepKindTool, &book
			_, err = gates.Decide(ctx, f.engine, f.project, f.begin(t, decided).Gate.ID,
				&gates.Decision{ID: "yes", Verdict: journal.GateVerdictApprove, DecidedBy: "test"})
			require.NoError(t, err)

			_, err = calls.EndRun(ctx, f.engine, f.project, f.run.ID, &calls.RunEnd{Status: status})
			require.NoError(t, err)
			detail := f.detail(t)
			steps := make([]journal.StepStatus, 0, len(detail.Steps))
			for i := range detail.Steps {
				steps = append(steps, detail.Steps[i].Status)
			}
			assert.Equal(t, []journal.StepStatus{
				journal.StepStatusAbandoned, journal.StepStatusAbandoned, journal.StepStatusAwaitingGate,
				journal.StepStatusAbandoned,
			}, steps)
			gates := map[int64]journal.GateStatus{}
			for i := range detail.Gates {
				gates[detail.Gates[i].Seq] = detail.Gates[i].Status
			}
			assert.Equal(t, map[int64]journal.GateStatus{
				1: journal.GateStatusCancelled, 2: journal.GateStatusCancelled, 3: journal.GateStatusPending,
				4: journal.GateStatusApproved,
			}, gates)

			// The program can still give the call up.
			_, err = calls.Abandon(ctx, f.engine, f.project, f.run.ID, 1, waits.ClientCallID, nil)
			require.NoError(t, err)
		})
	}
}

func TestOneSDKPassHoldsARun(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	first, second := f.sdk("first"), f.sdk("second")
	require.NoError(t, first.register())
	first.attach(t)
	require.NoError(t, first.begin(refund(first.agent)))
	require.ErrorIs(t, second.register(), calls.ErrRunBusy)
	require.NoError(t, first.register(), "it registers again before each attachment")

	// A shim works beside the pass.
	assert.Equal(t, calls.ActionExecute, f.begin(t, merge(f.attach(t, "shim"))).Action)

	// The end of the first attachment gives the run to the next pass, for good.
	first.die()
	require.NoError(t, second.register())
	require.ErrorIs(t, first.begin(refund(first.agent)), calls.ErrRunTaken, "without an attachment")
	require.ErrorIs(t, first.register(), calls.ErrRunTaken)
	first.attach(t)
	require.ErrorIs(t, first.begin(refund(first.agent)), calls.ErrRunTaken)
	second.attach(t)
	call := refund(second.agent)
	answer := f.begin(t, call)
	assertInDoubt(t, &answer, 1)
	_, err := calls.Claim(context.Background(), f.engine, f.project, f.run.ID, 1,
		calls.Claimant{ClientCallID: call.ClientCallID, ExecutorID: first.id}, 0)
	require.ErrorIs(t, err, calls.ErrRunTaken)

	// Also after the end of the second one.
	second.die()
	require.ErrorIs(t, first.register(), calls.ErrRunTaken)
	require.NoError(t, f.sdk("third").register())
}

func TestOneSDKRunHasOneKey(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	first, other := f.sdk("first"), f.sdk("other")
	other.key = "ticket-2"
	require.NoError(t, first.register())
	err := other.register()
	require.ErrorIs(t, err, calls.ErrOtherProgram)
	assert.Contains(t, err.Error(), `"ticket-1"`)
}

// After a restart nobody knows yet whether the pass before is alive: it can attach again. The two
// passes lost their attachment at the same time.
func TestTheStartGraceKeepsTheRunOfAnSDKPass(t *testing.T) {
	t.Parallel()
	for _, returns := range []bool{true, false} {
		f := newFixture(t, shortGrace)
		first, second := f.sdk("first"), f.sdk("second")
		require.NoError(t, first.register())
		f.engine.Close()
		f.engine = supervisor.New(f.db, 300*time.Millisecond)
		t.Cleanup(f.engine.Close)

		require.ErrorIs(t, second.register(), calls.ErrRunBusy)
		if returns {
			require.NoError(t, first.register())
			first.attach(t)
		}
		_, err := f.engine.AwaitLiveness(context.Background(), "nobody")
		require.NoError(t, err)
		if returns {
			require.ErrorIs(t, second.register(), calls.ErrRunBusy)
			require.NoError(t, first.begin(refund(first.agent)))
			continue
		}
		require.NoError(t, second.register())
		first.attach(t)
		require.ErrorIs(t, first.begin(refund(first.agent)), calls.ErrRunTaken)
	}
}

// fail completes a call with an error result.
func (f *fixture) fail(t *testing.T, c *calls.Call) {
	t.Helper()
	answer := f.begin(t, c)
	require.Equal(t, calls.ActionExecute, answer.Action)
	_, err := calls.Complete(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Result: json.RawMessage(`"no"`), IsError: true})
	require.NoError(t, err)
}

// A read runs at least once: a new pass gets no error of a read, and a fork does not either. The
// error of a write is its outcome.
func TestAFailedReadRunsAgain(t *testing.T) {
	t.Parallel()
	read := func(a *agent) *calls.Call { return a.readCall(`{}`) }
	named := func(a *agent) *calls.Call {
		c := a.readCall(`{}`)
		name := "look"
		c.StepName = &name
		return c
	}
	for _, call := range []func(*agent) *calls.Call{read, named} {
		f := newFixture(t, shortGrace)
		first := f.attach(t, "first")
		f.fail(t, call(first))
		f.fail(t, refund(first))
		first.die()

		second := f.attach(t, "second")
		again := call(second)
		answer := f.begin(t, again)
		require.Equal(t, calls.ActionExecute, answer.Action)
		f.complete(t, &answer, again.ClientCallID, `"seen"`)
		answer = f.begin(t, refund(second))
		assert.Equal(t, calls.ActionReplay, answer.Action)
		assert.True(t, answer.Step.IsError)
		second.die()

		third := f.begin(t, call(f.attach(t, "third")))
		assert.Equal(t, calls.ActionReplay, third.Action, "the read has a result now")
		assert.JSONEq(t, `"seen"`, string(third.Value))

		f.replay(t, 0)
		forked := f.attach(t, "forked")
		answer = f.begin(t, call(forked))
		assert.Equal(t, calls.ActionReplay, answer.Action)
		assert.JSONEq(t, `"seen"`, string(answer.Value))
		assert.Equal(t, calls.ActionReplay, f.begin(t, refund(forked)).Action)
		assert.Equal(t, calls.ActionExecute, f.begin(t, merge(forked)).Action, "the failed read is not left in the set")
	}
}

// The steps of the calls that a served tool made are served with it: of tools, of MCP tools and of
// models.
func TestAReplayOfNestedTools(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	tool := func(a *agent, name string) *calls.Call {
		c := a.stepCall(name, `{}`)
		c.Kind, c.Tool = journal.StepKindTool, &name
		return c
	}
	outer := tool(recorder, "process")
	began := f.begin(t, outer)
	f.record(t, tool(recorder, "process#1 > notify"), `"sent"`)
	f.record(t, tool(recorder, "process#1 > notify#1 > log"), `"kept"`)
	for _, kind := range []journal.StepKind{journal.StepKindMCP, journal.StepKindModel} {
		inner := recorder.mergeCall(`{}`)
		name := "process#1 > github/merge:" + string(kind)
		inner.Kind, inner.StepName = kind, &name
		f.record(t, inner, `{}`)
	}
	f.complete(t, &began, outer.ClientCallID, `"done"`)
	f.replay(t, 0)

	agent := f.attach(t, "agent")
	held := f.begin(t, tool(agent, "other"))
	assert.Equal(t, calls.ActionWait, held.Action, "the outer tool is left")
	assert.Equal(t, calls.ActionReplay, f.begin(t, tool(agent, "process")).Action)
	assert.Equal(t, calls.ActionExecute, f.begin(t, tool(agent, "another")).Action)
}

// A read that failed and ran again has a second step, and its nested calls keep the name that they
// got from the occurrence of the first one.
func TestAReplayOfToolsInAReadThatRanAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	recorder := f.attach(t, "recorder")
	look := func(a *agent) *calls.Call {
		c := a.readCall(`{}`)
		name := "look"
		c.Tool, c.StepName, c.Occurrence = &name, &name, 1
		return c
	}
	f.fail(t, look(recorder))
	answer := f.begin(t, look(recorder))
	require.Equal(t, "look#2", answer.Step.StepKey)
	log := recorder.stepCall("look#1 > log", `{}`)
	log.Kind, log.Tool = journal.StepKindTool, log.StepName
	f.record(t, log, `"kept"`)
	f.complete(t, &answer, *answer.Step.ClientCallID, `"seen"`)
	f.replay(t, 0)

	agent := f.attach(t, "agent")
	assert.Equal(t, calls.ActionReplay, f.begin(t, look(agent)).Action)
	assert.Equal(t, calls.ActionExecute, f.begin(t, merge(agent)).Action, "no nested step is left")
}

// A pass that did not get an answer makes new calls of that name after it got each outcome of the
// name. The call that got the outcome again does not count. A pass that counts it gives its next
// call another number than a later pass, so that call does not run.
func TestANamedWriteAfterThePassGotEachOutcome(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	call := func(a *agent, args string, occurrence int64) (*calls.Call, calls.Answer) {
		t.Helper()
		c := a.stepCall("charge", args)
		c.Occurrence = occurrence
		return c, f.begin(t, c)
	}
	notReceived := func(c *calls.Call, answer *calls.Answer) {
		t.Helper()
		undelivered := true
		_, err := calls.Complete(t.Context(), f.engine, f.project, f.run.ID, answer.Step.Seq,
			&calls.Completion{ClientCallID: c.ClientCallID, Result: json.RawMessage(`"charged"`), Undelivered: &undelivered})
		require.NoError(t, err)
	}
	const user1, user2 = `{"user":1}`, `{"user":2}`

	first := f.attach(t, "sdk-1")
	c, answer := call(first, user1, 1)
	notReceived(c, &answer)
	_, answer = call(first, user2, 2)
	assert.Equal(t, calls.ActionDeny, answer.Action, "the outcome is owed")
	_, answer = call(first, user1, 2)
	assert.Equal(t, `"charged"`, string(answer.Value))
	_, answer = call(first, user1, 3)
	assert.Equal(t, calls.ActionDeny, answer.Action, "the pass counted a call without a step")
	c, answer = call(first, user1, 2)
	require.Equal(t, calls.ActionExecute, answer.Action)
	f.complete(t, &answer, c.ClientCallID, `"charged again"`)
	first.die()

	second := f.attach(t, "sdk-2")
	c, answer = call(second, user1, 1)
	require.Equal(t, calls.ActionReplay, answer.Action)
	notReceived(c, &answer)
	_, answer = call(second, user1, 2)
	assert.Equal(t, `"charged"`, string(answer.Value))
	_, answer = call(second, user2, 2)
	assert.Equal(t, calls.ActionDeny, answer.Action, "the first pass left a step")
	_, answer = call(second, user1, 2)
	assert.Equal(t, `"charged again"`, string(answer.Value))
	_, answer = call(second, user2, 3)
	assert.Equal(t, calls.ActionExecute, answer.Action)
}
