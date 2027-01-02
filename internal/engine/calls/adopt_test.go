package calls_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/policy"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
)

// heldFixture returns a fixture in which each write of a connection to github waits on an approval
// gate, in the fixture's project and in the project other: an armed replay holds them.
func heldFixture(t *testing.T) (f *fixture, other uuid.UUID) {
	t.Helper()
	f = newFixture(t, shortGrace)
	other = f.otherProject(t)
	for _, project := range []uuid.UUID{other, f.project} {
		source := f.newRunOn(t, project, nil, nil)
		recorder := f.attach(t, "recorder-"+project.String())
		c := recorder.mergeCall(`{"recorded": true}`)
		answer, err := calls.Begin(context.Background(), f.engine, project, source.ID, c)
		require.NoError(t, err)
		_, err = calls.Complete(context.Background(), f.engine, project, source.ID, answer.Step.Seq,
			&calls.Completion{ClientCallID: c.ClientCallID, Result: json.RawMessage(`{}`)})
		require.NoError(t, err)
		_, err = calls.ForkRun(context.Background(), f.engine, project, source.ID, &calls.Fork{})
		require.NoError(t, err)
	}
	return f, other
}

// held makes a write that waits on an approval gate.
func (c *connection) held(args string) (*calls.Call, calls.Answer) {
	c.t.Helper()
	call, answer := c.call(args, nil)
	require.Equal(c.t, calls.ActionWait, answer.Action, answer.Reason)
	require.Equal(c.t, journal.GateKindApproval, answer.Gate.Kind)
	require.Equal(c.t, answer.Step.RunID, answer.Gate.RunID)
	require.Equal(c.t, answer.Step.Seq, answer.Gate.Seq)
	require.Equal(c.t, c.project, answer.Gate.ProjectID)
	return call, answer
}

func (c *connection) claim(call *calls.Call, answer *calls.Answer) (calls.Answer, error) {
	return calls.Claim(context.Background(), c.f.engine, c.project, answer.Step.RunID, answer.Step.Seq,
		calls.Claimant{ClientCallID: call.ClientCallID, ExecutorID: call.ExecutorID}, 0)
}

func (c *connection) withdraw(call *calls.Call) {
	c.t.Helper()
	require.NoError(c.t, calls.Withdraw(context.Background(), c.f.engine, c.project, c.id, call.ClientCallID))
}

func decideGate(t *testing.T, f *fixture, project, gate uuid.UUID, d gates.Decision) {
	t.Helper()
	d.ID, d.DecidedBy = uuid.NewString(), "local"
	_, err := gates.Decide(context.Background(), f.engine, project, gate, &d)
	require.NoError(t, err)
}

func approve(t *testing.T, f *fixture, answer *calls.Answer) {
	t.Helper()
	decideGate(t, f, answer.Gate.ProjectID, answer.Gate.ID, gates.Decision{Verdict: journal.GateVerdictApprove})
}

func (f *fixture) step(t *testing.T, project uuid.UUID, answer *calls.Answer) journal.Step {
	t.Helper()
	reads, err := f.engine.Journal(context.Background())
	require.NoError(t, err)
	detail, err := reads.GetRun(context.Background(), project, answer.Step.RunID)
	require.NoError(t, err)
	return detail.Steps[answer.Step.Seq-1]
}

// Two equal calls whose callers live are two writes: each gets a gate, and one approval runs one.
func TestTwoLiveHoldersHaveTwoGates(t *testing.T) {
	t.Parallel()
	f, _ := heldFixture(t)
	one, two := f.connect(t, &journal.Executor{ID: "one"}), f.connect(t, &journal.Executor{ID: "two"})
	oneCall, oneAnswer := one.held(`{"pr": 1}`)
	twoCall, twoAnswer := two.held(`{"pr": 1}`)
	require.NotEqual(t, oneAnswer.Gate.ID, twoAnswer.Gate.ID)

	approve(t, f, &oneAnswer)
	claimed, err := two.claim(twoCall, &twoAnswer)
	require.NoError(t, err)
	assert.Equal(t, calls.ActionWait, claimed.Action, "the approval is not for this call")
	claimed, err = one.claim(oneCall, &oneAnswer)
	require.NoError(t, err)
	assert.Equal(t, calls.ActionExecute, claimed.Action)
}

// A call that is made again takes over the gate of the caller that is gone, in its own run and
// project. The decision, taken before or after, is for one call.
func TestARetriedCallAdoptsTheGate(t *testing.T) {
	t.Parallel()
	comment := "not today"
	for _, tt := range []struct {
		name string
		// giveUp is true for a holder that lives and gave its call up, as at the hold limit.
		giveUp, otherProject, decideFirst bool
		decision                          gates.Decision
		want                              calls.Action
		value                             string
	}{
		{name: "the holder died", decision: gates.Decision{Verdict: journal.GateVerdictApprove}, want: calls.ActionExecute, value: `{"pr": 1}`},
		{name: "the decision came first", decideFirst: true, decision: gates.Decision{Verdict: journal.GateVerdictApprove}, want: calls.ActionExecute, value: `{"pr": 1}`},
		{name: "another project", otherProject: true, decision: gates.Decision{Verdict: journal.GateVerdictApprove}, want: calls.ActionExecute, value: `{"pr": 1}`},
		{name: "the holder gave up", giveUp: true, decision: gates.Decision{Verdict: journal.GateVerdictApprove}, want: calls.ActionExecute, value: `{"pr": 1}`},
		{
			name: "edited arguments", giveUp: true, decideFirst: true,
			decision: gates.Decision{Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"pr": 2}`)}, want: calls.ActionExecute, value: `{"pr": 2}`,
		},
		{name: "a rejection", giveUp: true, decideFirst: true, decision: gates.Decision{Verdict: journal.GateVerdictReject, Comment: &comment}, want: calls.ActionDeny},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, other := heldFixture(t)
			first := f.connect(t, &journal.Executor{ID: "first"})
			call, held := first.held(`{"pr": 1}`)
			if tt.giveUp {
				first.withdraw(call)
				first.withdraw(call)
				assert.Equal(t, journal.StepStatusAbandoned, f.step(t, f.project, &held).Status)
			} else {
				first.die()
			}
			if tt.decideFirst {
				decideGate(t, f, f.project, held.Gate.ID, tt.decision)
			}

			next := f.connect(t, &journal.Executor{ID: "next"})
			if tt.otherProject {
				next.project = other
			}
			retry, answer := next.held(`{"pr": 1}`)
			assert.Equal(t, held.Gate.ID, answer.Gate.ID)
			assert.Equal(t, held.Gate.OriginRunID, answer.Gate.OriginRunID, "adoption keeps the run that opened the gate")
			assert.NotEqual(t, held.Step.RunID, answer.Step.RunID)
			again, err := calls.Resolve(context.Background(), f.engine, next.project, retry)
			require.NoError(t, err)
			assert.Equal(t, answer.Step.Seq, again.Step.Seq, "the begin, sent again")
			if !tt.giveUp {
				old := f.step(t, f.project, &held)
				assert.Equal(t, journal.StepStatusSuperseded, old.Status)
				assert.NotNil(t, old.EndedAt)
			}

			reads, err := f.engine.Journal(context.Background())
			require.NoError(t, err)
			for project, want := range map[uuid.UUID]int{next.project: 1, map[bool]uuid.UUID{true: f.project, false: other}[tt.otherProject]: 0} {
				n, err := reads.CountGates(context.Background(), journal.GateFilter{ProjectID: project})
				require.NoError(t, err)
				assert.Equal(t, want, n, "the gate is in the inbox of its new holder")
			}

			if !tt.decideFirst {
				decideGate(t, f, next.project, answer.Gate.ID, tt.decision)
			}
			for range 2 {
				claimed, err := next.claim(retry, &answer)
				require.NoError(t, err)
				require.Equal(t, tt.want, claimed.Action, claimed.Reason)
				if tt.value != "" {
					assert.JSONEq(t, tt.value, string(claimed.Value))
				} else {
					assert.Contains(t, claimed.Reason, comment)
				}
			}
			_, third := next.held(`{"pr": 1}`)
			assert.NotEqual(t, held.Gate.ID, third.Gate.ID, "a decision is for one call")
		})
	}
}

// The gates that no other call takes over: those of other arguments, of a cancelled run, and
// those whose time passed.
func TestAGateThatNobodyAdopts(t *testing.T) {
	t.Parallel()
	t.Run("other arguments", func(t *testing.T) {
		t.Parallel()
		f, _ := heldFixture(t)
		first := f.connect(t, &journal.Executor{ID: "first"})
		_, held := first.held(`{"pr": 1}`)
		first.die()
		_, answer := f.connect(t, &journal.Executor{ID: "next"}).held(`{"pr": 2}`)
		assert.NotEqual(t, held.Gate.ID, answer.Gate.ID)
	})
	t.Run("a cancelled run", func(t *testing.T) {
		t.Parallel()
		f, _ := heldFixture(t)
		first := f.connect(t, &journal.Executor{ID: "first"})
		_, held := first.held(`{"pr": 1}`)
		approve(t, f, &held)
		f.endRun(t, f.project, held.Step.RunID)
		first.die()
		_, answer := f.connect(t, &journal.Executor{ID: "next"}).held(`{"pr": 1}`)
		assert.NotEqual(t, held.Gate.ID, answer.Gate.ID)
	})
	t.Run("an expired gate", func(t *testing.T) {
		t.Parallel()
		f, _ := heldFixture(t)
		first := f.connect(t, &journal.Executor{ID: "first"})
		_, held := first.held(`{"pr": 1}`)
		approve(t, f, &held)
		first.die()
		f.exec(t, fmt.Sprintf(`UPDATE engine_gates SET expires_at = 1 WHERE id = '%s'`, held.Gate.ID))
		_, answer := f.connect(t, &journal.Executor{ID: "next"}).held(`{"pr": 1}`)
		assert.NotEqual(t, held.Gate.ID, answer.Gate.ID)
	})
	// A step name means something only in its own program.
	t.Run("a step of another program", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		f.record(t, f.attach(t, "recorder").stepCall("refund", `{"n": 1}`), `{}`)
		source := f.replay(t, 0)
		first := f.attach(t, "first")
		c := first.stepCall("refund", `{"n": 2}`)
		held := f.begin(t, c)
		require.Equal(t, calls.ActionWait, held.Action)
		first.die()
		f.run = source
		f.replay(t, 0)
		answer := f.begin(t, f.attach(t, "next").stepCall("refund", `{"n": 2}`))
		require.Equal(t, calls.ActionWait, answer.Action)
		assert.NotEqual(t, held.Gate.ID, answer.Gate.ID)
	})
}

// Two agents can each have an MCP server with one name that is not the same one: a git server in
// another repository, or another account. An approval for one of them is not for the other.
func TestAnApprovalIsForOneUpstream(t *testing.T) {
	t.Parallel()
	command, otherCommand, url := "sha-command", "sha-other-command", "https://mcp.example"
	for name, tt := range map[string]struct {
		first, next journal.Executor
		adopts      bool
	}{
		"the same command":     {journal.Executor{UpstreamSHA256: &command}, journal.Executor{UpstreamSHA256: &command}, true},
		"another command":      {journal.Executor{UpstreamSHA256: &command}, journal.Executor{UpstreamSHA256: &otherCommand}, false},
		"another directory":    {journal.Executor{UpstreamSHA256: &command}, journal.Executor{UpstreamSHA256: &command, Cwd: "/other"}, false},
		"a URL has no such":    {journal.Executor{UpstreamSHA256: &command, UpstreamURL: &url}, journal.Executor{UpstreamSHA256: &command, UpstreamURL: &url, Cwd: "/other"}, true},
		"an old shim, no hash": {journal.Executor{}, journal.Executor{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := heldFixture(t)
			tt.first.ID, tt.next.ID = "first", "next"
			first := f.connect(t, &tt.first)
			call, held := first.held(`{"pr": 1}`)
			approve(t, f, &held)
			first.withdraw(call)
			_, answer := f.connect(t, &tt.next).held(`{"pr": 1}`)
			assert.Equal(t, tt.adopts, held.Gate.ID == answer.Gate.ID)
			if !tt.adopts {
				assert.Equal(t, journal.GateStatusApproved, f.gateOf(t, &held).Status, "the approval stays for its own server")
			}
		})
	}
}

// A program with a run key is killed while its step waits, and starts again with the key. Its step gets
// the gate that is there, decided or not, and a start after the end gets the recorded outcome.
func TestAnSDKProgramThatStartsAgainKeepsItsGate(t *testing.T) {
	t.Parallel()
	pay, comment := "pay", "too much"
	for name, tt := range map[string]struct {
		decideFirst, tool bool
		decision          gates.Decision
		want              calls.Action
	}{
		"approved while it was gone": {decideFirst: true, decision: gates.Decision{Verdict: journal.GateVerdictApprove}, want: calls.ActionExecute},
		"approved after the restart": {decision: gates.Decision{Verdict: journal.GateVerdictApprove}, want: calls.ActionExecute},
		"a tool":                     {tool: true, decideFirst: true, decision: gates.Decision{Verdict: journal.GateVerdictApprove}, want: calls.ActionExecute},
		"rejected while it was gone": {decideFirst: true, decision: gates.Decision{Verdict: journal.GateVerdictReject, Comment: &comment}, want: calls.ActionDeny},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, `{"servers": {"sdk": {"tools": [{"match": "pay", "verdict": "require_approval"}]}}}`)
			start := func(id string) (*sdk, *calls.Call) {
				program := f.sdk(id)
				require.NoError(t, program.register())
				program.attach(t)
				c := program.stepCall(pay, `{"amount": 5}`)
				if tt.tool {
					c.Kind, c.Tool = journal.StepKindTool, &pay
				}
				return program, c
			}
			first, c := start("first")
			held := f.begin(t, c)
			require.Equal(t, calls.ActionWait, held.Action)
			first.die()
			if tt.decideFirst {
				f.decide(t, &held, tt.decision)
			}

			second, c := start("second")
			again := f.begin(t, c)
			require.Equal(t, calls.ActionWait, again.Action, again.Reason)
			require.Equal(t, held.Gate.ID, again.Gate.ID)
			if !tt.decideFirst {
				f.decide(t, &again, tt.decision)
			}
			claimed := f.claim(t, &again, c)
			require.Equal(t, tt.want, claimed.Action, claimed.Reason)
			if tt.want == calls.ActionExecute {
				f.complete(t, &again, c.ClientCallID, `{"paid": 5}`)
			}
			second.die()

			_, c = start("third")
			third := f.begin(t, c)
			assert.Equal(t, again.Step.Seq, third.Step.Seq)
			if tt.want == calls.ActionExecute {
				require.Equal(t, calls.ActionReplay, third.Action, third.Reason)
				assert.JSONEq(t, `{"paid": 5}`, string(third.Value))
				return
			}
			require.Equal(t, calls.ActionDeny, third.Action)
			assert.True(t, third.Recorded)
			assert.Contains(t, third.Reason, comment)
		})
	}
}

// A user who releases or cancels the armed replay ends its hold. Then the retry of a held call runs,
// although nobody decided on its gate, and a decision that somebody took still counts for it.
func TestAfterTheArmOnlyADecisionHolds(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		verdict journal.GateVerdict
		want    calls.Action
	}{
		"no decision": {want: calls.ActionExecute},
		"a rejection": {verdict: journal.GateVerdictReject, want: calls.ActionWait},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := heldFixture(t)
			c := f.connect(t, &journal.Executor{ID: "agent"})
			call, held := c.held(`{"pr": 1}`)
			c.withdraw(call)
			if tt.verdict != "" {
				decideGate(t, f, f.project, held.Gate.ID, gates.Decision{Verdict: tt.verdict})
			}
			f.exec(t, `UPDATE engine_runs SET status = 'cancelled' WHERE status = 'armed'`)
			retry, answer := c.call(`{"pr": 1}`, nil)
			require.Equal(t, tt.want, answer.Action)
			if tt.want == calls.ActionWait {
				require.Equal(t, held.Gate.ID, answer.Gate.ID)
				claimed, err := c.claim(retry, &answer)
				require.NoError(t, err)
				assert.Equal(t, calls.ActionDeny, claimed.Action)
			}
		})
	}
}

// After a restart of the server nobody knows whether the holder lives. An equal call waits for
// the end of the start grace, and does not take the gate of a holder that attaches again.
func TestTheStartGraceProtectsAHolder(t *testing.T) {
	t.Parallel()
	for _, back := range []bool{true, false} {
		t.Run(fmt.Sprintf("back=%t", back), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f, _ := heldFixture(t)
				holder := f.connect(t, &journal.Executor{ID: "holder"})
				call, held := holder.held(`{"pr": 1}`)
				f.engine.Close()
				holder.die()
				const grace = 3 * time.Second
				f.engine = supervisor.New(f.db, grace)
				defer f.engine.Close()

				started := time.Now()
				next := f.connect(t, &journal.Executor{ID: "next"})
				answered := make(chan calls.Answer)
				go func() {
					_, answer := next.held(`{"pr": 1}`)
					answered <- answer
				}()
				synctest.Wait()
				select {
				case <-answered:
					require.FailNow(t, "the begin has an answer during the start grace")
				default:
				}
				if back {
					time.Sleep(time.Second)
					f.connect(t, &journal.Executor{ID: "holder"})
				}
				answer := <-answered
				if back {
					assert.NotEqual(t, held.Gate.ID, answer.Gate.ID, "the holder lives")
					approve(t, f, &held)
					claimed, err := holder.claim(call, &held)
					require.NoError(t, err)
					assert.Equal(t, calls.ActionExecute, claimed.Action)
					return
				}
				assert.GreaterOrEqual(t, time.Since(started), grace)
				assert.Equal(t, held.Gate.ID, answer.Gate.ID)
			})
		})
	}
}

// The agent can go between the claim and the send. Then the approval is there again, and the
// retry runs once.
func TestAnAbandonedApprovalIsForTheRetry(t *testing.T) {
	t.Parallel()
	for name, giveBack := range map[string]func(*connection, *calls.Call, *calls.Answer) error{
		"abandon": func(c *connection, call *calls.Call, a *calls.Answer) error {
			_, err := calls.Abandon(context.Background(), c.f.engine, c.project, a.Step.RunID, a.Step.Seq, call.ClientCallID, nil)
			return err
		},
		"withdraw": func(c *connection, call *calls.Call, _ *calls.Answer) error {
			return calls.Withdraw(context.Background(), c.f.engine, c.project, c.id, call.ClientCallID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := heldFixture(t)
			c := f.connect(t, &journal.Executor{ID: "agent"})
			call, held := c.held(`{"pr": 1}`)
			approve(t, f, &held)
			claimed, err := c.claim(call, &held)
			require.NoError(t, err)
			require.Equal(t, calls.ActionExecute, claimed.Action)

			_, err = calls.Abandon(context.Background(), f.engine, c.project, held.Step.RunID, held.Step.Seq, "another call", nil)
			require.ErrorIs(t, err, calls.ErrNotHeld, "only the claimant gives the approval back")
			for range 2 {
				require.NoError(t, giveBack(c, call, &held))
			}
			assert.Equal(t, journal.StepStatusAbandoned, f.step(t, f.project, &held).Status)
			gate := f.gateOf(t, &held)
			assert.Equal(t, journal.GateStatusApproved, gate.Status)
			assert.Nil(t, gate.ConsumedRunID)
			assert.Nil(t, gate.ConsumedSeq)

			retry, answer := c.held(`{"pr": 1}`)
			assert.Equal(t, held.Gate.ID, answer.Gate.ID)
			claimed, err = c.claim(retry, &answer)
			require.NoError(t, err)
			assert.Equal(t, calls.ActionExecute, claimed.Action)
			c.end(retry, &answer, calls.Completion{Result: json.RawMessage(`{}`)})
			_, next := c.held(`{"pr": 1}`)
			assert.NotEqual(t, held.Gate.ID, next.Gate.ID, "the approval ran a call")
		})
	}
}

// An SDK program gives a call up when it cannot take the edited arguments of the decision. The next
// call must not get the same decision again.
func TestARefusedEditIsUsedUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.replay(t, 0)
	program := f.attach(t, "program")
	c := program.toolCall("charge", `{"amount": 5}`)
	held := f.begin(t, c)
	require.Equal(t, calls.ActionWait, held.Action)
	f.decide(t, &held, gates.Decision{Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"amount": 7}`)})
	require.Equal(t, calls.ActionExecute, f.claim(t, &held, c).Action)
	f.giveUp(t, held.Step.Seq, c)

	next := f.begin(t, program.toolCall("charge", `{"amount": 5}`))
	require.Equal(t, calls.ActionWait, next.Action)
	assert.NotEqual(t, held.Gate.ID, next.Gate.ID)
	assert.Equal(t, journal.GateStatusPending, next.Gate.Status)
}

// An approval that a claim used is not there again when the claimant dies: the write may have run.
func TestAClaimantThatDiesKeepsTheApproval(t *testing.T) {
	t.Parallel()
	f, _ := heldFixture(t)
	c := f.connect(t, &journal.Executor{ID: "agent"})
	call, held := c.held(`{"pr": 1}`)
	approve(t, f, &held)
	claimed, err := c.claim(call, &held)
	require.NoError(t, err)
	require.Equal(t, calls.ActionExecute, claimed.Action)
	c.die()
	require.Eventually(t, func() bool {
		return f.step(t, f.project, &held).Status == journal.StepStatusInDoubt
	}, time.Minute, time.Millisecond)
	assert.Equal(t, journal.GateStatusConsumed, f.gateOf(t, &held).Status)
	_, answer := f.connect(t, &journal.Executor{ID: "next"}).held(`{"pr": 1}`)
	assert.NotEqual(t, held.Gate.ID, answer.Gate.ID)
}

// A call that its executor withdrew claims nothing, also when it waits on the gate of another
// call's write in doubt.
func TestAWithdrawnCallClaimsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	second, c, waiting := f.inDoubt(t, merge)
	ctx := context.Background()
	require.NoError(t, calls.Withdraw(ctx, f.engine, f.project, second.id, c.ClientCallID))
	f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictApprove})
	_, err := calls.Claim(ctx, f.engine, f.project, f.run.ID, waiting.Step.Seq,
		calls.Claimant{ClientCallID: c.ClientCallID, ExecutorID: c.ExecutorID}, 0)
	require.ErrorIs(t, err, calls.ErrWithdrawn)
	assert.Equal(t, journal.GateStatusApproved, f.gateOf(t, &waiting).Status)

	again := merge(second)
	answer := f.begin(t, again)
	assert.Equal(t, waiting.Gate.ID, answer.Gate.ID)
	assert.Equal(t, calls.ActionExecute, f.claim(t, &answer, again).Action)
}

// A holder whose attachment broke hears that another call took its gate over, also when the gate
// moved to another project while its claim waited.
func TestAHolderThatComesBackHearsOfTheAdoption(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f, other := heldFixture(t)
		holder := f.connect(t, &journal.Executor{ID: "holder"})
		call, held := holder.held(`{"pr": 1}`)
		claimed := make(chan error, 1)
		go func() {
			_, err := calls.Claim(context.Background(), f.engine, f.project, held.Step.RunID, held.Step.Seq,
				calls.Claimant{ClientCallID: call.ClientCallID, ExecutorID: call.ExecutorID}, time.Hour)
			claimed <- err
		}()
		synctest.Wait() // the claim waits for the decision
		holder.die()
		next := f.connect(t, &journal.Executor{ID: "next"})
		next.project = other
		_, answer := next.held(`{"pr": 1}`)
		require.Equal(t, held.Gate.ID, answer.Gate.ID)
		require.ErrorIs(t, <-claimed, calls.ErrNotAttached)

		holder = f.connect(t, &journal.Executor{ID: "holder"})
		late, err := holder.claim(call, &held)
		require.NoError(t, err)
		assert.Equal(t, calls.ActionDeny, late.Action)
		assert.Contains(t, late.Reason, "A later call took over")
		assert.Nil(t, late.Gate)
	})
}

// A new pass of a replay run takes over the divergence gate of the pass before, with the recorded
// step that the decision used.
func TestAReplayAdoptsItsDivergenceGate(t *testing.T) {
	t.Parallel()
	candidate := int64(1)
	for name, d := range map[string]gates.Decision{
		"approve":      {Verdict: journal.GateVerdictApprove},
		"use recorded": {Verdict: journal.GateVerdictUseRecorded, CandidateSeq: &candidate},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
			f.replay(t, 0)
			first := f.attach(t, "first")
			held := f.begin(t, first.mergeCall(`{"pr": 2}`))
			require.Equal(t, calls.ActionWait, held.Action)
			first.die()
			f.decide(t, &held, d)

			next := f.attach(t, "next")
			c := next.mergeCall(`{"pr": 2}`)
			answer := f.begin(t, c)
			require.Equal(t, calls.ActionWait, answer.Action)
			require.Equal(t, held.Gate.ID, answer.Gate.ID)
			assert.True(t, answer.Step.Diverged)
			claimed := f.claim(t, &answer, c)
			steps := f.detail(t).Steps
			require.Len(t, steps, 2)
			assert.Equal(t, journal.StepStatusSuperseded, steps[0].Status)
			assert.Nil(t, steps[0].SourceSeq)
			if d.Verdict == journal.GateVerdictApprove {
				assert.Equal(t, calls.ActionExecute, claimed.Action)
				return
			}
			require.Equal(t, calls.ActionReplay, claimed.Action)
			assert.JSONEq(t, `{"merged": 1}`, string(claimed.Value))
			assert.Equal(t, candidate, *steps[1].SourceSeq)
		})
	}
}

// How long the caller holds the call comes from the policy of the run, else from what was measured
// with the MCP client over stdio, else it is 50 s.
func TestHoldFor(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		policy string
		client string
		front  bool // the client uses the /mcp/ front
		want   time.Duration
	}{
		"no policy":                      {want: 50 * time.Second},
		"Claude Code":                    {client: "claude-code", want: 9 * time.Minute},
		"Claude Code with a hold_for":    {client: "claude-code", policy: `{"defaults": {"hold_for": "2m"}}`, want: 2 * time.Minute},
		"Claude Code on the /mcp/ front": {client: "claude-code", front: true, want: 50 * time.Second},
		"another client":                 {client: "cursor", want: 50 * time.Second},
		"no hold_for":                    {policy: `{"defaults": {"verdict": "allow"}}`, want: 50 * time.Second},
		"the defaults":                   {policy: `{"defaults": {"hold_for": "2m"}}`, want: 2 * time.Minute},
		"a rule":                         {policy: `{"defaults": {"hold_for": "2m"}, "servers": {"github": {"tools": [{"match": "merge", "hold_for": "4s"}]}}}`, want: 4 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			if tt.policy != "" {
				f.usePolicy(t, tt.policy)
			}
			f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
			f.replay(t, 0)
			agent := f.attach(t, "agent")
			if tt.client != "" {
				e := &journal.Executor{ID: agent.id, Kind: journal.ExecutorKindShim, Cwd: "/work", ClientInfo: &journal.ClientInfo{Name: tt.client}}
				if !tt.front {
					group := "terminal"
					e.CaptureGroup = &group
				}
				_, err := calls.RegisterExecutor(context.Background(), f.engine, f.project, e)
				require.NoError(t, err)
			}
			answer := f.begin(t, agent.mergeCall(`{"pr": 2}`))
			require.Equal(t, calls.ActionWait, answer.Action)
			assert.Equal(t, tt.want, answer.HoldFor)
		})
	}
}

// heldCall is a call of the random test that waits on a gate, or claimed its approval.
type heldCall struct {
	*calls.Call
	by      *connection
	answer  calls.Answer
	running bool
}

// TestRandomHoldsRunEachApprovalOnce lets agents make equal writes that all wait for an approval,
// give them up, claim, die and start again, in two projects, while a user decides and the server
// restarts. No write runs without an approval, and no approval runs two. None is lost either: an
// agent that makes the call again gets each one that did not run.
//
// An armed replay holds the writes, or a policy that the user changes all the time (#595). Then the
// version of the run of each call says what can happen to it: also run without an approval, at once or
// when the time of the gate passed, or not run at all.
func TestRandomHoldsRunEachApprovalOnce(t *testing.T) {
	t.Parallel()
	t.Run("an armed replay", func(t *testing.T) {
		t.Parallel()
		randomHolds(t, nil)
	})
	t.Run("a policy that changes", func(t *testing.T) {
		t.Parallel()
		randomHolds(t, []holdRule{
			{verdict: policy.VerdictRequireApproval, timeout: time.Hour, onTimeout: journal.GateTimeoutDeny},
			{verdict: policy.VerdictRequireApproval, timeout: 10 * time.Second, onTimeout: journal.GateTimeoutDeny},
			{verdict: policy.VerdictRequireApproval, timeout: 10 * time.Second, onTimeout: journal.GateTimeoutAllow},
			{verdict: policy.VerdictRequireApproval, timeout: time.Hour, onTimeout: journal.GateTimeoutDeny, reads: true},
			{verdict: policy.VerdictAllow},
			{verdict: policy.VerdictDeny},
		})
	})
}

// holdRule is what a policy of the random test says about each write.
type holdRule struct {
	verdict   policy.Verdict
	timeout   time.Duration
	onTimeout journal.GateTimeoutAction
	reads     bool
}

func (r *holdRule) document() string {
	rule := fmt.Sprintf(`"verdict": %q`, r.verdict)
	if r.timeout > 0 {
		rule += fmt.Sprintf(`, "gate_timeout": %q, "on_timeout": %q`, r.timeout, r.onTimeout)
	}
	if r.reads {
		rule += `, "effect": "read"`
	}
	return mergePolicy(rule)
}

// randomHolds is the test with an armed replay, or with these rules. The policy of the first one is
// active at the start and at the end.
func randomHolds(t *testing.T, rules []holdRule) {
	seeds := modelSeeds(t)
	var adoptions, givenBack, timedOut int
	events := 40
	if rules != nil {
		events = 100 // fewer calls wait
	}
	synctest.Test(t, func(t *testing.T) {
		var f *fixture
		var other uuid.UUID
		if rules == nil {
			f, other = heldFixture(t)
		} else {
			f = newFixture(t, shortGrace)
			other = f.otherProject(t)
		}
		var versions []*holdRule // versions[n-1] is version n
		usePolicy := func(rule *holdRule) {
			if len(versions) == 0 || *versions[len(versions)-1] != *rule {
				f.usePolicy(t, rule.document())
				versions = append(versions, rule)
			}
		}
		f.exec(t, "PRAGMA synchronous = OFF") // no power cuts here
		for seed := range seeds {
			random := rand.New(rand.NewPCG(seed, 589))
			var log []string
			logf := func(format string, args ...any) { log = append(log, fmt.Sprintf(format, args...)) }
			check := func(ok bool, rule string, args ...any) {
				if !ok {
					t.Helper()
					t.Fatalf("seed %d: %s\n%v", seed, fmt.Sprintf(rule, args...), log)
				}
			}
			var live []*connection
			var waiting []*heldCall
			started := 0
			connect := func() *connection {
				started++
				c := f.connect(t, &journal.Executor{ID: fmt.Sprintf("agent-%d-%d", seed, started)})
				if random.IntN(2) == 0 {
					c.project = other
				}
				live = append(live, c)
				return c
			}
			holder := map[uuid.UUID]string{} // gate: the call that begin gave it to last
			ran, used, approved := map[uuid.UUID]int{}, map[uuid.UUID]bool{}, map[uuid.UUID]bool{}
			expires := map[uuid.UUID]time.Time{} // of a gate with an approval
			// begin returns nil for a call that the policy ran or denied.
			begin := func(c *connection, key int) *heldCall {
				call, answer := c.call(fmt.Sprintf(`{"seed": %d, "key": %d}`, seed, key), nil)
				rule := &holdRule{verdict: policy.VerdictRequireApproval, onTimeout: journal.GateTimeoutDeny}
				if rules != nil {
					rule = versions[*answer.Step.PolicyVersion-1]
				}
				if answer.Action != calls.ActionWait {
					logf("%s, %s: %s", call.ClientCallID, rule.verdict, answer.Action)
					want := map[policy.Verdict]calls.Action{policy.VerdictAllow: calls.ActionExecute, policy.VerdictDeny: calls.ActionDeny}[rule.verdict]
					check(answer.Action == want, "%s: %s with the verdict %s", call.ClientCallID, answer.Action, rule.verdict)
					if want == calls.ActionExecute {
						c.end(call, &answer, calls.Completion{Result: json.RawMessage(`{}`)})
					}
					return nil
				}
				open := answer.Gate.Status == journal.GateStatusPending
				check(rule.verdict == policy.VerdictRequireApproval || rule.verdict == policy.VerdictAllow && !open,
					"%s waits on a gate that is %s with the verdict %s", call.ClientCallID, answer.Gate.Status, rule.verdict)
				check(!open || answer.Gate.OnTimeout == rule.onTimeout, "%s: the gate of %s ends with %s", call.ClientCallID, rule.onTimeout, answer.Gate.OnTimeout)
				if before := holder[answer.Gate.ID]; before != "" {
					adoptions++
					check(!slices.ContainsFunc(waiting, func(w *heldCall) bool { return w.ClientCallID == before }),
						"%s took the gate of %s, which still waits", call.ClientCallID, before)
				}
				holder[answer.Gate.ID] = call.ClientCallID
				logf("%s waits on %s (%s)", call.ClientCallID, answer.Gate.ID, answer.Gate.Status)
				return &heldCall{Call: call, by: c, answer: answer}
			}
			claim := func(h *heldCall) (over bool) {
				claimed, err := h.by.claim(h.Call, &h.answer)
				require.NoError(t, err)
				logf("%s claims: %s %s", h.ClientCallID, claimed.Action, claimed.Reason)
				if claimed.Action == calls.ActionExecute {
					late := h.answer.Gate.OnTimeout == journal.GateTimeoutAllow && !time.Now().Before(h.answer.Gate.ExpiresAt)
					check(approved[h.answer.Gate.ID] || late, "%s runs without an approval", h.ClientCallID)
					if !approved[h.answer.Gate.ID] {
						timedOut++
					}
					h.running, used[h.answer.Gate.ID] = true, true
				}
				return claimed.Action == calls.ActionDeny
			}
			run := func(h *heldCall) {
				ran[h.answer.Gate.ID]++
				check(ran[h.answer.Gate.ID] == 1, "the approval %s runs two calls", h.answer.Gate.ID)
				h.by.end(h.Call, &h.answer, calls.Completion{Result: json.RawMessage(`{}`)})
			}
			if rules != nil {
				usePolicy(&rules[0])
			}
			connect()
			for range events {
				var h *heldCall
				at := -1
				if len(waiting) > 0 {
					at = random.IntN(len(waiting))
					h = waiting[at]
				}
				drop := func() { waiting = slices.Delete(waiting, at, at+1) }
				switch event := random.IntN(14); {
				case event < 3 || h == nil:
					if h := begin(live[random.IntN(len(live))], random.IntN(2)); h != nil {
						waiting = append(waiting, h)
					}
				case event == 12 && rules != nil:
					rule := &rules[random.IntN(len(rules))]
					logf("the user stores %+v", *rule)
					usePolicy(rule)
				case event == 13 && rules != nil && random.IntN(2) == 0:
					logf("time passes")
					time.Sleep(11 * time.Second)
				case event < 6 && h.running:
					run(h)
					drop()
				case event < 6:
					if claim(h) {
						drop()
					}
				case event == 6: // the hold limit, a cancel, or a stream that closed after the claim
					h.by.withdraw(h.Call)
					logf("%s gives up", h.ClientCallID)
					if h.running {
						givenBack++
						used[h.answer.Gate.ID] = false
					}
					_, err := h.by.claim(h.Call, &h.answer)
					require.ErrorIs(t, err, calls.ErrWithdrawn)
					drop()
				case event < 9:
					reads, err := f.engine.Journal(context.Background())
					require.NoError(t, err)
					project := []uuid.UUID{f.project, other}[random.IntN(2)]
					pending := journal.GateStatusPending
					list, err := reads.ListGates(context.Background(), journal.GateFilter{ProjectID: project, Status: &pending, Limit: 100})
					require.NoError(t, err)
					for _, g := range list.Gates {
						if holder[g.ID] == "" || random.IntN(2) == 0 {
							continue // of an earlier seed, or later
						}
						verdict := journal.GateVerdictApprove
						if random.IntN(4) == 0 {
							verdict = journal.GateVerdictReject
						}
						approved[g.ID], expires[g.ID] = verdict == journal.GateVerdictApprove, g.ExpiresAt
						decideGate(t, f, project, g.ID, gates.Decision{Verdict: verdict})
						logf("the user decides %s: %s", g.ID, verdict)
					}
				case event == 9:
					c := live[random.IntN(len(live))]
					logf("%s dies", c.id)
					c.die()
					live = slices.DeleteFunc(live, func(l *connection) bool { return l == c })
					waiting = slices.DeleteFunc(waiting, func(w *heldCall) bool { return w.by == c })
					connect()
				case event == 10 && len(live) < 3:
					connect()
				case event == 11 && random.IntN(3) == 0:
					// A write that runs now can be in doubt after the restart: that is for
					// TestRandomProgramsRunEachWriteOnce.
					waiting = slices.DeleteFunc(waiting, func(w *heldCall) bool {
						if w.running {
							run(w)
						}
						return w.running
					})
					logf("the server restarts")
					for _, c := range live {
						c.die()
					}
					f.engine.Close()
					f.engine = supervisor.New(f.db, shortGrace)
					t.Cleanup(f.engine.Close)
					for _, c := range live {
						// Before the begin of another agent: the grace is over in a moment.
						detach, err := f.engine.Attach(context.Background(), c.id)
						require.NoError(t, err)
						t.Cleanup(detach)
						c.die = detach
					}
				}
			}
			// The last agent makes each call until a gate waits for the user.
			for _, c := range live {
				c.die()
			}
			live, waiting = nil, nil
			if rules != nil {
				usePolicy(&rules[0])
			}
			last := connect()
			for key := range 2 {
				for {
					h := begin(last, key)
					if h.answer.Gate.Status == journal.GateStatusPending {
						last.withdraw(h.Call)
						break
					}
					if !claim(h) {
						run(h)
					}
				}
			}
			for gate, yes := range approved {
				check(!yes || used[gate] || !time.Now().Before(expires[gate]), "nobody gets the approval %s", gate)
			}
			last.die()
		}
	})
	assert.Positive(t, adoptions)
	assert.Positive(t, givenBack)
	assert.Equal(t, rules != nil, timedOut > 0)
}
