package calls_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// shimOf connects a shim of the MCP server github, whose agent is a pass of its own.
func (f *fixture) shimOf(t *testing.T, id string) *connection {
	t.Helper()
	server := "github"
	c := f.connect(t, &journal.Executor{ID: id, Server: &server})
	c.pass = "pass of " + id
	return c
}

// poll claims the call of a task, as the shim of the connection does for a tasks/get.
func (c *connection) poll(call *calls.Call, answer *calls.Answer) (calls.Answer, error) {
	return calls.Claim(context.Background(), c.f.engine, c.project, answer.Step.RunID, answer.Step.Seq,
		calls.Claimant{ClientCallID: call.ClientCallID, ExecutorID: c.id, PassID: c.pass}, 0)
}

func (c *connection) requirePoll(call *calls.Call, answer *calls.Answer, want calls.Action) calls.Answer {
	c.t.Helper()
	polled, err := c.poll(call, answer)
	require.NoError(c.t, err)
	require.Equal(c.t, want, polled.Action, polled.Reason)
	return polled
}

func (c *connection) cancelTask(call *calls.Call, answer *calls.Answer) error {
	return calls.CancelTask(context.Background(), c.f.engine, c.project, answer.Step.RunID,
		calls.Claimant{ClientCallID: call.ClientCallID, ExecutorID: c.id})
}

func (f *fixture) awaitStatus(t *testing.T, answer *calls.Answer, status journal.StepStatus) {
	t.Helper()
	require.Eventually(t, func() bool { return f.step(t, f.project, answer).Status == status }, time.Minute, time.Millisecond)
}

// The shim that made the call is gone, and another one polls: it gets the approved call, once. Each
// shim gets the outcome then, also after the end of the run, and an equal call is a new one.
func TestATaskIsPolledFromAnotherShim(t *testing.T) {
	t.Parallel()
	f, _ := heldFixture(t)
	first := f.shimOf(t, "first")
	call, held := first.held(`{"pr": 1}`)
	first.die()
	next, other := f.shimOf(t, "next"), f.shimOf(t, "other")
	next.requirePoll(call, &held, calls.ActionWait)
	decideGate(t, f, f.project, held.Gate.ID, gates.Decision{Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"pr": 2}`)})

	for range 2 { // the first answer can be lost
		claimed := next.requirePoll(call, &held, calls.ActionExecute)
		assert.JSONEq(t, `{"pr": 2}`, string(claimed.Value))
		assert.Equal(t, "merge", *claimed.Gate.Tool)
		assert.Equal(t, next.id, *claimed.Step.ExecutorID)
	}
	_, err := other.poll(call, &held)
	require.ErrorIs(t, err, calls.ErrCallRunning)

	undelivered := true
	next.end(call, &held, calls.Completion{Result: json.RawMessage(`"merged"`), Undelivered: &undelivered})
	_, err = calls.EndRun(context.Background(), f.engine, f.project, held.Step.RunID, &calls.RunEnd{Status: journal.RunStatusCompleted})
	require.NoError(t, err)
	for _, c := range []*connection{other, next} {
		polled := c.requirePoll(call, &held, calls.ActionReplay)
		assert.JSONEq(t, `"merged"`, string(polled.Value))
	}
	assert.Equal(t, int64(1), f.step(t, f.project, &held).Attempt)
}

// The session of a poll that got the outcome ends before its agent has that (#907). The next equal write
// of the agent gets the outcome, and does not run. The poll can come from another session than the one
// that made the call or ran it, and the handle is still good.
func TestAPolledOutcomeThatTheAgentDidNotGet(t *testing.T) {
	t.Parallel()
	undelivered, delivered, failed := true, false, "merged, and then failed"
	// runs polls the approved call of the session, which ends with c.
	runs := func(t *testing.T, one *connection, c calls.Completion) (*calls.Call, calls.Answer) {
		t.Helper()
		call, held := one.call(`{"pr": 1}`, nil)
		approve(t, one.f, &held)
		one.requirePoll(call, &held, calls.ActionExecute)
		c.Undelivered = &undelivered
		one.end(call, &held, c)
		return call, held
	}
	for name, tt := range map[string]struct {
		outcome func(t *testing.T, one *connection) (*calls.Call, calls.Answer)
		want    calls.Action
	}{
		"a result that the user supplies": {func(t *testing.T, one *connection) (*calls.Call, calls.Answer) {
			t.Helper()
			dies := one.f.shimOf(t, "dies")
			dies.pass = one.pass
			call, held := dies.call(`{"pr": 1}`, nil)
			approve(t, one.f, &held)
			dies.requirePoll(call, &held, calls.ActionExecute)
			dies.die()
			time.Sleep(time.Second)
			call, held = one.call(`{"pr": 1}`, nil)
			require.Equal(t, journal.GateKindInDoubt, held.Gate.Kind)
			one.f.decide(t, &held, gates.Decision{Verdict: journal.GateVerdictSupplyResult, Result: json.RawMessage(`"merged"`)})
			return call, held
		}, calls.ActionReplay},
		"the result of the call": {func(t *testing.T, one *connection) (*calls.Call, calls.Answer) {
			t.Helper()
			return runs(t, one, calls.Completion{Result: json.RawMessage(`"merged"`)})
		}, calls.ActionReplay},
		"the error of the call": {func(t *testing.T, one *connection) (*calls.Call, calls.Answer) {
			t.Helper()
			return runs(t, one, calls.Completion{Error: &failed})
		}, calls.ActionDeny},
	} {
		for _, then := range []string{"the agent has it", "the session ends", "the session ends, and another poll gets it"} {
			for _, byOther := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, %s, polled by another session %t", name, then, byOther), func(t *testing.T) {
					t.Parallel()
					synctest.Test(t, func(t *testing.T) {
						f := newFixture(t, shortGrace)
						f.usePolicy(t, mergePolicy(askPolicy))
						time.Sleep(time.Second)
						session := func(id string) *connection {
							c := f.shimOf(t, id)
							c.pass = "agent"
							return c
						}
						one, next := session("one"), session("next")
						polls := one
						if byOther {
							polls = session("polls")
						}
						call, held := tt.outcome(t, one)
						polls.requirePoll(call, &held, tt.want)
						if then == "the agent has it" {
							polls.end(call, &held, calls.Completion{Undelivered: &delivered})
						}
						polls.die()
						time.Sleep(time.Second)
						if strings.HasSuffix(then, "another poll gets it") {
							next.requirePoll(call, &held, tt.want)
							next.end(call, &held, calls.Completion{Undelivered: &delivered})
						}
						_, again := next.call(`{"pr": 1}`, nil)
						if then == "the session ends" {
							assert.Equal(t, tt.want, again.Action)
							assert.Equal(t, held.Step.Seq, again.Step.Seq)
						} else {
							assert.Equal(t, calls.ActionWait, again.Action, "a new write")
						}
						synctest.Wait()
					})
				})
			}
		}
	}
}

// Many polls at the same time get one approval once.
func TestPollsAtTheSameTimeRunOneCall(t *testing.T) {
	t.Parallel()
	f, _ := heldFixture(t)
	first := f.shimOf(t, "first")
	call, held := first.held(`{"pr": 1}`)
	approve(t, f, &held)
	shims := append(make([]*connection, 0, 6), first)
	for n := range 5 {
		shims = append(shims, f.shimOf(t, fmt.Sprint("shim ", n)))
	}
	ran := make(chan bool, len(shims))
	for _, c := range shims {
		go func() {
			polled, err := c.poll(call, &held)
			ran <- err == nil && polled.Action == calls.ActionExecute
		}()
	}
	n := 0
	for range shims {
		if <-ran {
			n++
		}
	}
	assert.Equal(t, 1, n)
}

// The outcome that a poll gets is used up for the pass that polls, and one that the agent did not get
// is for the next equal call.
func TestTheOutcomeOfATaskIsOwedUntilAPoll(t *testing.T) {
	t.Parallel()
	for _, polled := range []bool{true, false} {
		t.Run(fmt.Sprint("polled ", polled), func(t *testing.T) {
			t.Parallel()
			f, _ := heldFixture(t)
			c := f.shimOf(t, "agent")
			call, held := c.held(`{"pr": 1}`)
			approve(t, f, &held)
			c.requirePoll(call, &held, calls.ActionExecute)
			undelivered := true
			c.end(call, &held, calls.Completion{Result: json.RawMessage(`"merged"`), Undelivered: &undelivered})
			if polled {
				c.requirePoll(call, &held, calls.ActionReplay)
				_, next := c.held(`{"pr": 1}`)
				assert.NotEqual(t, held.Gate.ID, next.Gate.ID)
				return
			}
			again, answer := c.call(`{"pr": 1}`, nil)
			require.Equal(t, calls.ActionReplay, answer.Action)
			assert.JSONEq(t, `"merged"`, string(answer.Value))
			c.got(again, &answer)
			assert.JSONEq(t, `"merged"`, string(c.requirePoll(call, &held, calls.ActionReplay).Value))
		})
	}
}

// A shim that dies after it claimed the approval may have sent the call: no poll runs it again, and
// the next equal call asks a user.
func TestATaskWhoseShimDiedIsInDoubt(t *testing.T) {
	t.Parallel()
	f, _ := heldFixture(t)
	first := f.shimOf(t, "first")
	call, held := first.held(`{"pr": 1}`)
	approve(t, f, &held)
	first.requirePoll(call, &held, calls.ActionExecute)
	first.die()
	f.awaitStatus(t, &held, journal.StepStatusInDoubt)
	next := f.shimOf(t, "next")
	for range 2 {
		polled := next.requirePoll(call, &held, calls.ActionDeny)
		assert.Contains(t, polled.Reason, "may have run")
	}
	require.NoError(t, next.cancelTask(call, &held))
	assert.Equal(t, journal.StepStatusInDoubt, f.step(t, f.project, &held).Status)
}

// An executor that lost the answer to its claim, and its attachment, did not send the call. It says
// so with the cancel of the task, and the approval is for the next equal call.
func TestALostClaimOfATask(t *testing.T) {
	t.Parallel()
	f, _ := heldFixture(t)
	c := f.shimOf(t, "agent")
	call, held := c.held(`{"pr": 1}`)
	approve(t, f, &held)
	c.requirePoll(call, &held, calls.ActionExecute)
	c.die()
	f.awaitStatus(t, &held, journal.StepStatusInDoubt)
	detach, err := f.engine.Attach(context.Background(), c.id)
	require.NoError(t, err)
	t.Cleanup(detach)
	assert.Equal(t, calls.ClaimLost, c.requirePoll(call, &held, calls.ActionDeny).Reason)
	require.NoError(t, c.cancelTask(call, &held))
	assert.Equal(t, journal.GateStatusApproved, f.gateOf(t, &held).Status)
	again, answer := c.held(`{"pr": 1}`)
	require.Equal(t, held.Gate.ID, answer.Gate.ID)
	c.requirePoll(again, &answer, calls.ActionExecute)
}

// The cancel of a task leaves its gate, decided or not, to the next equal call. It changes nothing for
// a call that another shim runs, or that has its outcome.
func TestCancelTask(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ approved, claimed, byOther bool }{
		"before the decision":            {},
		"from another shim":              {byOther: true},
		"after the approval":             {approved: true},
		"approved, from another shim":    {approved: true, byOther: true},
		"claimed, and not sent":          {approved: true, claimed: true},
		"while the call of another runs": {approved: true, claimed: true, byOther: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := heldFixture(t)
			c, other := f.shimOf(t, "agent"), f.shimOf(t, "other")
			call, held := c.held(`{"pr": 1}`)
			if tt.approved {
				approve(t, f, &held)
			}
			if tt.claimed {
				c.requirePoll(call, &held, calls.ActionExecute)
			}
			by := c
			if tt.byOther {
				by = other
			}
			for range 2 {
				require.NoError(t, by.cancelTask(call, &held))
			}
			if tt.claimed && tt.byOther {
				assert.Equal(t, journal.StepStatusRunning, f.step(t, f.project, &held).Status)
				c.end(call, &held, calls.Completion{Result: json.RawMessage(`"merged"`)})
				require.NoError(t, by.cancelTask(call, &held))
				c.requirePoll(call, &held, calls.ActionReplay)
				return
			}
			_, err := by.poll(call, &held)
			require.ErrorIs(t, err, calls.ErrWithdrawn)
			third := f.shimOf(t, "third")
			assert.Equal(t, calls.GaveUp, third.requirePoll(call, &held, calls.ActionDeny).Reason)
			again, answer := third.held(`{"pr": 1}`)
			require.Equal(t, held.Gate.ID, answer.Gate.ID)
			if !tt.approved {
				approve(t, f, &answer)
			}
			third.requirePoll(again, &answer, calls.ActionExecute)
		})
	}
}

// A later equal call takes the gate over from a task whose shim is gone. The task ends then.
func TestATaskLosesItsGateToALaterCall(t *testing.T) {
	t.Parallel()
	f, _ := heldFixture(t)
	first := f.shimOf(t, "first")
	call, held := first.held(`{"pr": 1}`)
	first.die()
	next := f.shimOf(t, "next")
	again, answer := next.held(`{"pr": 1}`)
	require.Equal(t, held.Gate.ID, answer.Gate.ID)
	approve(t, f, &answer)
	assert.Equal(t, calls.TakenOver, next.requirePoll(call, &held, calls.ActionDeny).Reason)
	next.requirePoll(again, &answer, calls.ActionExecute)
}

// A task that waits on the gate of a write in doubt gets the step with the approval, once. After a
// cancel no shim gets it.
func TestATaskThatWaitsForAWriteInDoubt(t *testing.T) {
	t.Parallel()
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprint("cancelled ", cancelled), func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			_, call, waiting := f.inDoubt(t, merge)
			next, other := f.shimOf(t, "next"), f.shimOf(t, "other")
			next.requirePoll(call, &waiting, calls.ActionWait)
			if cancelled {
				require.NoError(t, next.cancelTask(call, &waiting))
			}
			approve(t, f, &waiting)
			if cancelled {
				_, err := other.poll(call, &waiting)
				require.ErrorIs(t, err, calls.ErrWithdrawn)
				assert.Equal(t, journal.GateStatusApproved, f.gateOf(t, &waiting).Status)
				return
			}
			assert.Equal(t, int64(2), next.requirePoll(call, &waiting, calls.ActionExecute).Step.Attempt)
			_, err := other.poll(call, &waiting)
			require.ErrorIs(t, err, calls.ErrCallRunning)
			next.end(call, &waiting, calls.Completion{Result: json.RawMessage(`"again"`)})
			assert.JSONEq(t, `"again"`, string(other.requirePoll(call, &waiting, calls.ActionReplay).Value))
		})
	}
}

// The step that such a task waits on can be of another executor than the one of the task. Still no shim in
// front of another MCP server with the same name gets the call.
func TestATaskThatWaitsForAWriteInDoubtIsForItsServer(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	_, call, waiting := f.inDoubt(t, merge)
	approve(t, f, &waiting)
	github, hash := "github", "another command"
	stranger := f.connect(t, &journal.Executor{ID: "stranger", Server: &github, UpstreamSHA256: &hash})
	stranger.pass = "stranger"
	_, err := stranger.poll(call, &waiting)
	require.ErrorIs(t, err, calls.ErrNotHeld)
	f.shimOf(t, "next").requirePoll(call, &waiting, calls.ActionExecute)
}

// A rejection and an expiry end the task with the text of a call that is held.
func TestATaskThatIsNotApproved(t *testing.T) {
	t.Parallel()
	f, _ := heldFixture(t)
	c, other := f.shimOf(t, "agent"), f.shimOf(t, "other")
	call, held := c.held(`{"pr": 1}`)
	comment := "not today"
	decideGate(t, f, f.project, held.Gate.ID, gates.Decision{Verdict: journal.GateVerdictReject, Comment: &comment})
	const want = "This call did not run: it was rejected in Continua. The comment: not today"
	assert.Equal(t, want, other.requirePoll(call, &held, calls.ActionDeny).Reason)
	assert.Equal(t, want, c.requirePoll(call, &held, calls.ActionDeny).Reason)
}

// Continua answers for a task only in its project, and to a shim that is in front of its MCP server.
func TestATaskIsForItsProjectAndServer(t *testing.T) {
	t.Parallel()
	f, project := heldFixture(t)
	c := f.shimOf(t, "agent")
	call, held := c.held(`{"pr": 1}`)
	approve(t, f, &held)
	github, gitlab, hash := "github", "gitlab", "another command"
	strangers := map[string]struct {
		*connection
		want error
	}{
		"another project":  {f.shimOf(t, "a"), store.ErrNotFound},
		"another server":   {f.connect(t, &journal.Executor{ID: "b", Server: &gitlab}), calls.ErrNotHeld},
		"another upstream": {f.connect(t, &journal.Executor{ID: "c", Server: &github, UpstreamSHA256: &hash}), calls.ErrNotHeld},
	}
	strangers["another project"].project = project
	for name, stranger := range strangers {
		stranger.pass = name
		for range 2 {
			_, err := stranger.poll(call, &held)
			require.ErrorIs(t, err, stranger.want, name)
			require.ErrorIs(t, stranger.cancelTask(call, &held), stranger.want, name)
		}
	}
	wrong := *call
	wrong.ClientCallID = uuid.NewString()
	_, err := c.poll(&wrong, &held)
	require.ErrorIs(t, err, calls.ErrNotHeld)
	require.ErrorIs(t, c.cancelTask(&wrong, &held), store.ErrNotFound)

	c.requirePoll(call, &held, calls.ActionExecute)
	c.end(call, &held, calls.Completion{Result: json.RawMessage(`"secret"`)})
	for name, stranger := range strangers {
		_, err := stranger.poll(call, &held)
		require.ErrorIs(t, err, stranger.want, name)
	}
}

// A read is never in doubt. When its shim dies, the task says that the result is lost.
func TestATaskOfAReadWhoseShimDied(t *testing.T) {
	t.Parallel()
	f, _ := heldFixture(t)
	c := f.shimOf(t, "agent")
	call, held := c.held(`{"pr": 1}`)
	approve(t, f, &held)
	c.requirePoll(call, &held, calls.ActionExecute)
	f.exec(t, `UPDATE engine_steps SET effect = 'read' WHERE status = 'running'`)
	next := f.shimOf(t, "next")
	_, err := next.poll(call, &held)
	require.ErrorIs(t, err, calls.ErrCallRunning)
	c.die()
	require.Eventually(t, func() bool { return f.engine.Liveness(c.id) == supervisor.LivenessGone }, time.Minute, time.Millisecond)
	polled := next.requirePoll(call, &held, calls.ActionDeny)
	assert.Contains(t, polled.Reason, calls.MakeAgain)
}

// The agent waits for the decision on a write in doubt, and another shim polls one of its tasks and runs
// the write. While that runs, an armed replay holds the next equal call of the agent as it holds each
// other write: the run of an unfinished call does not let it through.
func TestAnArmedReplayHoldsACallBesideATaskThatRuns(t *testing.T) {
	t.Parallel()
	f, _ := heldFixture(t)
	c, dies, next := f.shimOf(t, "agent"), f.shimOf(t, "dies"), f.shimOf(t, "next")
	call, held := c.held(`{"pr": 1}`)
	approve(t, f, &held)
	dies.requirePoll(call, &held, calls.ActionExecute)
	dies.die()
	f.awaitStatus(t, &held, journal.StepStatusInDoubt)
	again, waiting := c.call(`{"pr": 1}`, nil)
	require.Equal(t, journal.GateKindInDoubt, waiting.Gate.Kind)
	_, repeated := c.call(`{"pr": 1}`, nil)
	require.Equal(t, waiting.Gate.ID, repeated.Gate.ID)
	approve(t, f, &waiting)
	next.requirePoll(again, &waiting, calls.ActionExecute)

	_, beside := c.held(`{"pr": 1}`)
	assert.NotEqual(t, waiting.Gate.ID, beside.Gate.ID)
}

// openTask is a task that an agent of the random test has the handle of.
type openTask struct {
	*calls.Call
	answer calls.Answer
	// claimer is the shim that got the call, and sent is true once it sent it.
	claimer *connection
	sent    bool
}

// TestRandomPollsRunEachApprovalOnce lets shims make equal calls as tasks, poll and cancel the tasks of
// each other, lose answers, die and send late results, while a user approves. Each approval sends one
// call at most, and no call goes upstream without one. An armed replay holds the writes, or a policy.
func TestRandomPollsRunEachApprovalOnce(t *testing.T) {
	t.Parallel()
	for name, fixtureOf := range map[string]func(t *testing.T) *fixture{
		"an armed replay": func(t *testing.T) *fixture {
			t.Helper()
			f, _ := heldFixture(t)
			return f
		},
		"a policy": func(t *testing.T) *fixture {
			t.Helper()
			f := newFixture(t, shortGrace)
			f.usePolicy(t, mergePolicy(askPolicy))
			return f
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			randomPolls(t, fixtureOf)
		})
	}
}

func randomPolls(t *testing.T, fixtureOf func(t *testing.T) *fixture) {
	seeds := modelSeeds(t)
	synctest.Test(t, func(t *testing.T) {
		f := fixtureOf(t)
		f.exec(t, "PRAGMA synchronous = OFF") // no power cuts here
		sent, given := 0, 0
		for seed := range seeds {
			random := rand.New(rand.NewPCG(seed, 598))
			var log []string
			check := func(ok bool, rule string, args ...any) {
				if !ok {
					t.Helper()
					t.Fatalf("seed %d: %s\n%v", seed, fmt.Sprintf(rule, args...), log)
				}
			}
			started := 0
			connect := func() *connection {
				started++
				return f.shimOf(t, fmt.Sprintf("shim-%d-%d", seed, started))
			}
			live := []*connection{connect(), connect()}
			var tasks []*openTask
			ran, approved := map[uuid.UUID]int{}, map[uuid.UUID]bool{}
			waits := map[uuid.UUID]*journal.Gate{}
			for range 60 {
				c := live[random.IntN(len(live))]
				event := random.IntN(12)
				if event < 3 || len(tasks) == 0 {
					call, answer := c.call(fmt.Sprintf(`{"seed": %d, "key": %d}`, seed, random.IntN(2)), nil)
					log = append(log, fmt.Sprintf("%s: %s %s", call.ClientCallID, answer.Action, answer.Reason))
					check(answer.Action != calls.ActionExecute, "%s runs without a decision", call.ClientCallID)
					switch answer.Action {
					case calls.ActionWait:
						tasks = append(tasks, &openTask{Call: call, answer: answer})
						waits[answer.Gate.ID] = answer.Gate
					case calls.ActionReplay:
						c.got(call, &answer)
					}
					continue
				}
				h := tasks[random.IntN(len(tasks))]
				switch {
				case event < 7:
					if h.sent && h.claimer == c {
						continue // it knows that it sent the call
					}
					polled, err := c.poll(h.Call, &h.answer)
					log = append(log, fmt.Sprintf("%s polls %s: %s %s %v", c.id, h.ClientCallID, polled.Action, polled.Reason, err))
					check(err == nil || errors.Is(err, calls.ErrCallRunning) || errors.Is(err, calls.ErrWithdrawn), "poll: %v", err)
					if err != nil || polled.Action != calls.ActionExecute {
						if polled.Action == calls.ActionReplay {
							undelivered := random.IntN(3) == 0
							c.end(h.Call, &h.answer, calls.Completion{Undelivered: &undelivered})
						}
						continue
					}
					check(h.claimer == nil || h.claimer == c, "%s and %s get %s", c.id, fmt.Sprint(h.claimer), h.ClientCallID)
					check(approved[polled.Gate.ID], "%s runs without an approval", h.ClientCallID)
					h.claimer = c
					if random.IntN(2) == 0 {
						continue // the answer is lost
					}
					h.sent = true
					sent++
					ran[polled.Gate.ID]++
					check(ran[polled.Gate.ID] == 1, "the approval %s sends two calls", polled.Gate.ID)
				case event == 7 && h.sent:
					undelivered := true
					_, err := calls.Complete(context.Background(), f.engine, f.project, h.answer.Step.RunID, h.answer.Step.Seq,
						&calls.Completion{ClientCallID: h.ClientCallID, Result: json.RawMessage(`{}`), Undelivered: &undelivered})
					log = append(log, fmt.Sprintf("%s ends: %v", h.ClientCallID, err))
					// A user can have let an equal call run after the shim died.
					check(err == nil || errors.Is(err, calls.ErrNotHeld), "the end of %s: %v", h.ClientCallID, err)
				case event == 8 && (!h.sent || h.claimer != c), event == 7 && h.claimer != nil:
					if h.claimer != nil && !h.sent {
						c = h.claimer // it says that it did not send the call
						if !slices.Contains(live, c) {
							continue
						}
					}
					err := c.cancelTask(h.Call, &h.answer)
					log = append(log, fmt.Sprintf("%s cancels %s: %v", c.id, h.ClientCallID, err))
					if h.claimer == c && err == nil {
						h.claimer = nil
						given++
					}
				case event < 11:
					for id, g := range waits {
						if !approved[id] && random.IntN(2) == 0 {
							_, err := gates.Decide(context.Background(), f.engine, g.ProjectID, id,
								&gates.Decision{ID: uuid.NewString(), DecidedBy: "local", Verdict: journal.GateVerdictApprove})
							approved[id] = err == nil // the gate of a write in doubt can be over
							log = append(log, fmt.Sprintf("the user approves %s: %v", id, err))
						}
					}
				case event == 11:
					log = append(log, c.id+" dies")
					c.die()
					live[slices.Index(live, c)] = connect()
				}
			}
			for _, c := range live {
				c.die()
			}
		}
		assert.Positive(t, sent)
		assert.Positive(t, given)
	})
}
