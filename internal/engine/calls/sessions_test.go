package calls_test

import (
	"context"
	"encoding/json"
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
)

// life is one agent process, which can open many MCP sessions in the fixed run of f, or
// without a fixed run.
type life struct {
	f *fixture
	// pass is the life, and group what its shims know about the agent.
	pass, group string
	sessions    int
	unfixed     bool
}

func (l *life) connect(t *testing.T) *connection {
	t.Helper()
	l.sessions++
	e := &journal.Executor{ID: fmt.Sprintf("%s session %d", l.pass, l.sessions), RunID: &l.f.run.ID, CaptureGroup: &l.group}
	if l.unfixed {
		e.RunID = nil
	}
	c := l.f.connect(t, e)
	c.pass = l.pass
	return c
}

// agentLife is an agent process that its shims can tell from each other one.
func (f *fixture) agentLife(name string) *life { return &life{f: f, pass: name, group: name} }

// got says that the agent has the recorded result of the call.
func (c *connection) got(call *calls.Call, answer *calls.Answer) {
	got, undelivered := "The agent has the recorded result.", false
	c.end(call, answer, calls.Completion{Error: &got, Undelivered: &undelivered})
}

// write makes the call {} in a session, and completes it when it runs.
func (c *connection) write(t *testing.T) calls.Answer {
	t.Helper()
	call, answer := c.call(`{}`, nil)
	switch answer.Action {
	case calls.ActionExecute:
		c.end(call, &answer, calls.Completion{Result: json.RawMessage(fmt.Sprintf("%q", call.ClientCallID))})
	case calls.ActionReplay:
		c.got(call, &answer)
	}
	return answer
}

// An agent can open an MCP session for each call. The history of the run is not for it: it
// wants each of its calls. The next agent process gets each result once, also from many
// sessions.
func TestAnAgentWithASessionForEachCall(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		use := func(l *life) calls.Answer {
			c := l.connect(t)
			defer c.die()
			return c.write(t)
		}
		first := f.agentLife("first")
		for range 4 {
			assert.Equal(t, calls.ActionExecute, use(first).Action)
		}
		second := f.agentLife("second")
		got := map[string]bool{}
		for range 4 {
			answer := use(second)
			require.Equal(t, calls.ActionReplay, answer.Action)
			assert.Empty(t, answer.Reason)
			got[string(answer.Value)] = true
		}
		assert.Len(t, got, 4)
		assert.Equal(t, calls.ActionExecute, use(second).Action)
		assert.Equal(t, calls.ActionExecute, use(second).Action)
	})
}

// The session of a write can end while the agent lives. The agent then makes the write again
// in another session, and it does not run twice.
func TestAnAgentWhoseSessionEndsDuringAWrite(t *testing.T) {
	t.Parallel()
	yes, no := true, false
	for _, tt := range []struct {
		name string
		// early is a result that arrives before the retry, and undelivered what the shim says of it.
		early       bool
		undelivered *bool
		// running delivers it before the server sees the end of the session.
		running bool
		want    []calls.Action
	}{
		{name: "no result", want: []calls.Action{calls.ActionWait, calls.ActionWait}},
		{name: "a late result", early: true, want: []calls.Action{calls.ActionReplay, calls.ActionExecute}},
		{name: "a late result that the agent did not get", early: true, undelivered: &yes, want: []calls.Action{calls.ActionReplay, calls.ActionExecute}},
		{name: "a result that the agent did not get", early: true, undelivered: &yes, running: true, want: []calls.Action{calls.ActionReplay, calls.ActionExecute}},
		{name: "a late result that the agent got", early: true, undelivered: &no, want: []calls.Action{calls.ActionExecute}},
		{name: "a result", early: true, running: true, want: []calls.Action{calls.ActionExecute}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				time.Sleep(time.Second) // the server sees the end of a session at once
				agent := f.agentLife("agent")
				one := agent.connect(t)
				call, answer := one.call(`{}`, nil)
				require.Equal(t, calls.ActionExecute, answer.Action)
				end := calls.Completion{Result: json.RawMessage(`"late"`), Undelivered: tt.undelivered}
				if !tt.running {
					one.die()
				}
				if tt.early {
					one.end(call, &answer, end)
				}
				one.die()
				for i, want := range tt.want {
					retry := agent.connect(t).write(t)
					assert.Equal(t, want, retry.Action, "retry %d", i+1)
					if want == calls.ActionReplay {
						assert.JSONEq(t, `"late"`, string(retry.Value))
						assert.NotEmpty(t, retry.Reason, "the agent can see that the call did not run")
					}
				}
				if !tt.early {
					one.end(call, &answer, end)
					assert.JSONEq(t, `"late"`, string(agent.connect(t).write(t).Value))
					assert.Equal(t, calls.ActionExecute, agent.connect(t).write(t).Action)
				}
			})
		})
	}
}

// Without a fixed run, the retry of a write in another session finds the run of that write by
// the write. The begin of the retry gets that run first: when its answer is lost, the begin
// that goes again names the run, and does not run the write in a new run. The answer that
// gives the result can be lost too, and says again that the call did not run.
func TestALostAnswerInTheRunOfAWriteInDoubt(t *testing.T) {
	t.Parallel()
	for _, lost := range []string{"none", "the run", "the result", "both"} {
		t.Run(lost, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				time.Sleep(time.Second) // the server sees the end of a session at once
				agent := &life{f: f, pass: "agent", group: "agent", unfixed: true}
				one := agent.connect(t)
				call, write := one.call(`{}`, nil)
				require.Equal(t, calls.ActionExecute, write.Action)
				one.die()
				one.end(call, &write, calls.Completion{Result: json.RawMessage(`"late"`)})

				retry := agent.connect(t).mergeCall(`{}`)
				retry.PassID = "agent"
				resolve := func() (calls.Answer, error) {
					return calls.Resolve(context.Background(), f.engine, f.project, retry)
				}
				// answers is how often the begin goes: once more when its answer is lost.
				answers := func(answer string) int {
					if lost == answer || lost == "both" {
						return 2
					}
					return 1
				}
				var changed *calls.RunChangedError
				for range answers("the run") {
					_, err := resolve()
					require.ErrorAs(t, err, &changed)
					assert.Equal(t, write.Step.RunID, changed.RunID)
				}
				retry.OccurrenceRunID = &changed.RunID
				for range answers("the result") {
					answer, err := resolve()
					require.NoError(t, err)
					assert.Equal(t, calls.ActionReplay, answer.Action)
					assert.Equal(t, write.Step.RunID, answer.Step.RunID)
					assert.Equal(t, write.Step.Seq, answer.Step.Seq)
					assert.JSONEq(t, `"late"`, string(answer.Value))
					assert.NotEmpty(t, answer.Reason, "the agent can see that the call did not run")
				}
			})
		})
	}
}

// The result of an earlier agent can be lost on its way too, each time that it is given.
func TestARecordedResultThatTheAgentDidNotGet(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		first := f.agentLife("first").connect(t)
		first.write(t)
		first.die()

		second, gone := f.agentLife("second"), true
		for range 3 {
			c := second.connect(t)
			call, answer := c.call(`{}`, nil)
			require.Equal(t, calls.ActionReplay, answer.Action)
			assert.JSONEq(t, `"first session 1-1"`, string(answer.Value))
			c.end(call, &answer, calls.Completion{Result: answer.Value, Undelivered: &gone})
			c.die()
		}
		assert.Equal(t, calls.ActionReplay, second.connect(t).write(t).Action)
		assert.Equal(t, calls.ActionExecute, second.connect(t).write(t).Action)
	})
}

// A session can end before the answer to a begin reaches the agent, or with the answer lost.
// Then the executor withdraws the call, without the answer and without the run: the recorded
// result goes back to the pass, and a step without an outcome is abandoned.
func TestAWithdrawnCall(t *testing.T) {
	t.Parallel()
	withdraw := func(f *fixture, c *connection, call *calls.Call) error {
		return calls.Withdraw(context.Background(), f.engine, f.project, c.id, call.ClientCallID)
	}
	t.Run("a recorded result", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newFixture(t, shortGrace)
			first := f.agentLife("first").connect(t)
			first.write(t)
			first.die()

			second := f.agentLife("second")
			c := second.connect(t)
			call, answer := c.call(`{}`, nil)
			require.Equal(t, calls.ActionReplay, answer.Action)
			c.die()
			require.NoError(t, withdraw(f, c, call))
			require.NoError(t, withdraw(f, c, call), "a repeated withdrawal changes nothing")
			again := second.connect(t).write(t)
			assert.Equal(t, calls.ActionReplay, again.Action)
			assert.JSONEq(t, `"first session 1-1"`, string(again.Value))
			assert.Equal(t, calls.ActionExecute, second.connect(t).write(t).Action)
		})
	})
	t.Run("a step without an outcome", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newFixture(t, shortGrace)
			agent := f.agentLife("agent")
			c := agent.connect(t)
			call, answer := c.call(`{}`, nil)
			require.Equal(t, calls.ActionExecute, answer.Action)
			c.die()
			require.NoError(t, withdraw(f, c, call))
			steps := f.detail(t).Steps
			require.Len(t, steps, 1)
			assert.Equal(t, journal.StepStatusAbandoned, steps[0].Status)
			assert.Equal(t, calls.ActionExecute, agent.connect(t).write(t).Action)
		})
	})
	t.Run("a call that went upstream", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newFixture(t, shortGrace)
			c := f.agentLife("agent").connect(t)
			call, answer := c.call(`{}`, nil)
			c.loseAnswer(call, &answer)
			c.die()
			require.NoError(t, withdraw(f, c, call))
			assert.Equal(t, journal.StepStatusInDoubt, f.detail(t).Steps[0].Status)
		})
	})
	t.Run("an executor that is still attached", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newFixture(t, shortGrace)
			c := f.agentLife("agent").connect(t)
			call, _ := c.call(`{}`, nil)
			require.NoError(t, withdraw(f, c, call))
			assert.Equal(t, journal.StepStatusAbandoned, f.detail(t).Steps[0].Status)
			_, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, call)
			require.ErrorIs(t, err, calls.ErrWithdrawn, "a late begin uses nothing up")

			late := c.mergeCall(`{}`)
			require.NoError(t, withdraw(f, c, late))
			_, err = calls.Begin(context.Background(), f.engine, f.project, f.run.ID, late)
			require.ErrorIs(t, err, calls.ErrWithdrawn, "the begin comes after the withdrawal")
			assert.Len(t, f.detail(t).Steps, 1)
		})
	})
	t.Run("an executor that goes before the answer", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newFixture(t, shortGrace)
			c := f.agentLife("agent").connect(t)
			call, _ := c.call(`{}`, nil)
			gone, cancel := context.WithCancel(context.Background())
			cancel()
			require.NoError(t, calls.Withdraw(gone, f.engine, f.project, c.id, call.ClientCallID))
			assert.Equal(t, journal.StepStatusAbandoned, f.detail(t).Steps[0].Status)
		})
	})
	t.Run("another call or project", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newFixture(t, shortGrace)
			c := f.agentLife("agent").connect(t)
			call, _ := c.call(`{}`, nil)
			c.die()
			ctx := context.Background()
			require.ErrorIs(t, calls.Withdraw(ctx, f.engine, f.project, c.id, ""), calls.ErrInvalidCall)
			require.NoError(t, calls.Withdraw(ctx, f.engine, f.project, c.id, "another call"))
			require.NoError(t, calls.Withdraw(ctx, f.engine, f.project, "another executor", call.ClientCallID))
			err := calls.Withdraw(ctx, f.engine, f.otherProject(t), c.id, call.ClientCallID)
			require.ErrorIs(t, err, journal.ErrNotFound)
			assert.Equal(t, journal.StepStatusInDoubt, f.detail(t).Steps[0].Status)
		})
	})
}

// Two sessions of an agent are open, and one of them gets the recorded result of an earlier agent.
// Until it is known whether the agent has that result, the same write of the other session waits:
// the agent can have cancelled the first one and made it again (#745).
func TestAnUnreadResultHoldsUpTheOtherSession(t *testing.T) {
	t.Parallel()
	undelivered := true
	for _, tt := range []struct {
		name string
		// then happens 100 ms after the begin of the other session.
		then func(f *fixture, one *connection, call *calls.Call, answer *calls.Answer)
		want calls.Action
		wait time.Duration
	}{
		{"the agent has it", func(_ *fixture, one *connection, call *calls.Call, answer *calls.Answer) {
			one.got(call, answer)
		}, calls.ActionExecute, 350 * time.Millisecond},
		{"the session wrote it, and the agent cancelled the call before", func(_ *fixture, one *connection, call *calls.Call, answer *calls.Answer) {
			one.got(call, answer)
			time.Sleep(200 * time.Millisecond)
			one.end(call, answer, calls.Completion{Result: answer.Value, Undelivered: &undelivered})
		}, calls.ActionReplay, 350 * time.Millisecond},
		{"the agent has it, and the begin comes again late", func(f *fixture, one *connection, call *calls.Call, answer *calls.Answer) {
			one.got(call, answer)
			again, err := calls.Resolve(context.Background(), f.engine, one.project, call)
			if err != nil || again.Action != calls.ActionReplay {
				panic(fmt.Sprint(again.Action, err))
			}
		}, calls.ActionExecute, 350 * time.Millisecond},
		{"the agent does not get it", func(_ *fixture, one *connection, call *calls.Call, answer *calls.Answer) {
			one.end(call, answer, calls.Completion{Result: answer.Value, Undelivered: &undelivered})
		}, calls.ActionReplay, 100 * time.Millisecond},
		{"the call is withdrawn", func(f *fixture, one *connection, call *calls.Call, _ *calls.Answer) {
			if err := calls.Withdraw(context.Background(), f.engine, f.project, one.id, call.ClientCallID); err != nil {
				panic(err)
			}
		}, calls.ActionReplay, 100 * time.Millisecond},
		{"the session ends without a word", func(_ *fixture, one *connection, _ *calls.Call, _ *calls.Answer) {
			one.die()
		}, calls.ActionReplay, 260 * time.Millisecond},
		{"the session says nothing", func(*fixture, *connection, *calls.Call, *calls.Answer) {}, "", time.Second},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				first := f.agentLife("first").connect(t)
				first.write(t)
				first.die()
				time.Sleep(time.Second)

				agent := f.agentLife("agent")
				one, two := agent.connect(t), agent.connect(t)
				call, answer := one.call(`{}`, nil)
				require.Equal(t, calls.ActionReplay, answer.Action)
				_, other, err := two.try(`{"another":"write"}`, nil)
				require.NoError(t, err)
				assert.Equal(t, calls.ActionExecute, other.Action, "another write does not wait")
				start := time.Now()
				go func() {
					time.Sleep(100 * time.Millisecond)
					tt.then(f, one, call, &answer)
				}()
				_, again, err := two.try(`{}`, nil)
				assert.InDelta(t, tt.wait, time.Since(start), float64(40*time.Millisecond))
				if tt.want == "" {
					require.ErrorIs(t, err, calls.ErrAnswerUnread)
					return
				}
				require.NoError(t, err)
				assert.Equal(t, tt.want, again.Action)
				if tt.want == calls.ActionReplay {
					assert.NotEmpty(t, again.Reason)
					assert.JSONEq(t, string(answer.Value), string(again.Value))
				}
				synctest.Wait()
			})
		})
	}
}

// The shim of a write ends after continua has the end of the call, and before the agent has it. The
// agent makes the write again in its next session, and gets that end once (#903).
func TestAnEndThatTheAgentDidNotGet(t *testing.T) {
	t.Parallel()
	yes, no, failed := true, false, "the MCP server answered with an error"
	result := json.RawMessage(`"ran"`)
	recorded := calls.Completion{Result: result, Undelivered: &no, AnswerFollows: true}
	delivered := calls.Completion{Undelivered: &no}
	for _, tt := range []struct {
		name string
		ends []calls.Completion
		want calls.Action
	}{
		{"the session ends without a word", []calls.Completion{recorded}, calls.ActionReplay},
		{"the record comes twice", []calls.Completion{recorded, recorded}, calls.ActionReplay},
		{"the write failed", []calls.Completion{{Error: &failed, Undelivered: &no, AnswerFollows: true}}, calls.ActionDeny},
		{"the agent has it", []calls.Completion{recorded, delivered}, calls.ActionExecute},
		{"the agent has it, and the record comes late", []calls.Completion{recorded, delivered, recorded}, calls.ActionExecute},
		{"the agent does not get it", []calls.Completion{recorded, {Result: result, Undelivered: &yes}}, calls.ActionReplay},
		{"a caller that does not know the field", []calls.Completion{{Result: result, Undelivered: &no}}, calls.ActionExecute},
	} {
		check := func(t *testing.T, traceOne, traceTwo *calls.TraceContext) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				time.Sleep(time.Second)
				agent := f.agentLife("agent")
				agent.unfixed = traceTwo != nil
				one, two := agent.connect(t), agent.connect(t)
				two.call(`{"other":1}`, traceTwo)
				call, answer := one.call(`{}`, traceOne)
				require.Equal(t, calls.ActionExecute, answer.Action)
				for _, end := range tt.ends {
					one.end(call, &answer, end)
				}
				one.die()
				time.Sleep(time.Second)

				_, again := two.call(`{}`, traceTwo)
				require.Equal(t, tt.want, again.Action)
				if tt.want != calls.ActionExecute {
					assert.Equal(t, answer.Step.Seq, again.Step.Seq)
					assert.Equal(t, answer.Step.RunID, again.Step.RunID)
					_, next := two.call(`{}`, traceTwo)
					assert.Equal(t, calls.ActionExecute, next.Action, "a write after the answer is new")
				}
				synctest.Wait()
			})
		}
		t.Run(tt.name, func(t *testing.T) { check(t, nil, nil) })
		t.Run(tt.name+", two runs", func(t *testing.T) { check(t, traced(1), traced(2)) })
	}

	t.Run("a read", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newFixture(t, shortGrace)
			agent := f.agentLife("agent")
			one, two := agent.connect(t), agent.connect(t)
			read := func(c *connection) (*calls.Call, calls.Answer) {
				call := c.readCall(`{}`)
				call.PassID = c.pass
				answer, err := calls.Resolve(context.Background(), f.engine, f.project, call)
				require.NoError(t, err)
				return call, answer
			}
			call, answer := read(one)
			one.end(call, &answer, recorded)
			start := time.Now()
			_, again := read(two)
			assert.Equal(t, calls.ActionExecute, again.Action)
			assert.Zero(t, time.Since(start), "a read waits for nobody")
			synctest.Wait()
		})
	})
	t.Run("a call that still runs", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, shortGrace)
		one := f.agentLife("agent").connect(t)
		call, answer := one.call(`{}`, nil)
		end := delivered
		end.ClientCallID = call.ClientCallID
		_, err := calls.Complete(context.Background(), f.engine, f.project, answer.Step.RunID, answer.Step.Seq, &end)
		require.ErrorIs(t, err, calls.ErrInvalidCall)
	})
}

// The MCP server of a write ended before its answer. The agent has the error that says so, and the word
// of that changes nothing: a user decides whether the write runs again (#903).
func TestTheAgentHasTheWordThatAWriteIsInDoubt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	one := f.agentLife("agent").connect(t)
	call, answer := one.call(`{}`, nil)
	no, lost := false, "the MCP server ended"
	one.end(call, &answer, calls.Completion{Error: &lost, OutcomeUnknown: true, Undelivered: &no, AnswerFollows: true})
	one.end(call, &answer, calls.Completion{Undelivered: &no})
	_, again := one.call(`{}`, nil)
	assertInDoubt(t, &again, answer.Step.Seq)
}

// The session of a call that waited on a gate ends after its claim got an outcome, and before the
// agent has that. The next equal write of the agent gets the outcome, and does not run.
func TestAClaimedOutcomeThatTheAgentDidNotGet(t *testing.T) {
	t.Parallel()
	for _, got := range []bool{false, true} {
		t.Run(fmt.Sprintf("the agent has it %t", got), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				time.Sleep(time.Second)
				agent := f.agentLife("agent")
				zero, one, two := agent.connect(t), agent.connect(t), agent.connect(t)
				zero.call(`{}`, nil)
				zero.die()
				time.Sleep(time.Second)
				call, waiting := one.call(`{}`, nil)
				assertInDoubt(t, &waiting, 1)
				f.decide(t, &waiting, gates.Decision{Verdict: journal.GateVerdictSupplyResult, Result: json.RawMessage(`"it ran"`)})
				claimed := f.claim(t, &waiting, call)
				require.Equal(t, calls.ActionReplay, claimed.Action)
				if got {
					one.got(call, &claimed)
					f.claim(t, &waiting, call) // a request that comes late tells nothing new
				}
				one.die()
				time.Sleep(time.Second)

				_, again := two.call(`{}`, nil)
				if got {
					assert.Equal(t, calls.ActionExecute, again.Action, "a new write")
				} else {
					require.Equal(t, calls.ActionReplay, again.Action)
					assert.JSONEq(t, `"it ran"`, string(again.Value))
				}
				synctest.Wait()
			})
		})
	}
}

// The agent cancels a write that runs in one session, and makes it again in the other one. That
// call waits for the end of the first one, also when the word of the cancel comes a little later
// than the begin, or when the write just ended (#801).
func TestACancelledWriteHoldsUpTheOtherSession(t *testing.T) {
	t.Parallel()
	yes, no, lost := true, false, "lost"
	cancelled := calls.Completion{Undelivered: &yes}
	result := json.RawMessage(`"ran"`)
	type end struct {
		at time.Duration
		calls.Completion
	}
	for _, tt := range []struct {
		name string
		// ends are what the first session says, at which time after the begin of the other one.
		ends []end
		dies time.Duration
		want calls.Action
		wait time.Duration
	}{
		{"it ends", []end{{0, cancelled}, {500 * time.Millisecond, calls.Completion{Result: result, Undelivered: &yes}}},
			0, calls.ActionReplay, 500 * time.Millisecond},
		{"it ends, and the word of the cancel is late", []end{
			{200 * time.Millisecond, cancelled}, {500 * time.Millisecond, calls.Completion{Result: result, Undelivered: &yes}},
		}, 0, calls.ActionReplay, 500 * time.Millisecond},
		{"it is in doubt", []end{{0, cancelled}, {900 * time.Millisecond, calls.Completion{Error: &lost, OutcomeUnknown: true, Undelivered: &yes}}},
			0, calls.ActionWait, 900 * time.Millisecond},
		{"it fails", []end{{0, cancelled}, {500 * time.Millisecond, calls.Completion{Error: &lost, Undelivered: &yes}}},
			0, calls.ActionDeny, 500 * time.Millisecond},
		{"its session ends", []end{{0, cancelled}}, 300 * time.Millisecond, calls.ActionWait, 300 * time.Millisecond},
		{"its session says nothing more", []end{{0, cancelled}}, 0, "", time.Second},
		{"it ended before the word of the cancel", []end{{-time.Millisecond, calls.Completion{Result: result, Undelivered: &no}}, {200 * time.Millisecond, cancelled}},
			0, calls.ActionReplay, 250 * time.Millisecond},
		{"it ends during the wait, before the word of the cancel", []end{
			{200 * time.Millisecond, calls.Completion{Result: result, Undelivered: &no}}, {400 * time.Millisecond, cancelled},
		}, 0, calls.ActionReplay, 450 * time.Millisecond},
		{"it ended, and the agent has the result", []end{{-time.Millisecond, calls.Completion{Result: result, Undelivered: &no}}},
			0, calls.ActionExecute, 250 * time.Millisecond},
		{"it ended two seconds ago, and the word of the cancel is late", []end{
			{-2100 * time.Millisecond, calls.Completion{Result: result, Undelivered: &no}}, {200 * time.Millisecond, cancelled},
		}, 0, calls.ActionReplay, 250 * time.Millisecond},
		{"it ended a while ago", []end{{-2400 * time.Millisecond, calls.Completion{Result: result, Undelivered: &no}}}, 0, calls.ActionExecute, 0},
		{"the agent wants both", nil, 0, calls.ActionExecute, 250 * time.Millisecond},
	} {
		// The sessions of an agent can have a run each, for the traces of their first calls.
		check := func(t *testing.T, traceOne, traceTwo *calls.TraceContext) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				time.Sleep(time.Second)
				agent := f.agentLife("agent")
				agent.unfixed = traceTwo != nil
				one, two := agent.connect(t), agent.connect(t)
				_, other := two.call(`{"other":1}`, traceTwo)
				call, answer := one.call(`{}`, traceOne)
				assert.Equal(t, traceTwo == nil, other.Step.RunID == answer.Step.RunID)
				require.Equal(t, calls.ActionExecute, answer.Action)
				time.Sleep(2 * time.Second)
				begin := time.Now().Add(3 * time.Second)
				for _, e := range tt.ends {
					time.AfterFunc(time.Until(begin.Add(e.at)), func() { one.end(call, &answer, e.Completion) })
				}
				if tt.dies > 0 {
					time.AfterFunc(time.Until(begin.Add(tt.dies)), one.die)
				}
				time.Sleep(time.Until(begin))
				synctest.Wait()
				_, again, err := two.try(`{}`, traceTwo)
				assert.InDelta(t, tt.wait, time.Since(begin), float64(40*time.Millisecond))
				if tt.want == "" {
					require.ErrorIs(t, err, calls.ErrAnswerUnread)
					return
				}
				require.NoError(t, err)
				assert.Equal(t, tt.want, again.Action)
				assert.Equal(t, tt.want == calls.ActionDeny, again.Recorded)
				if tt.want == calls.ActionReplay {
					assert.NotEmpty(t, again.Reason)
					assert.JSONEq(t, string(result), string(again.Value))
				}
				synctest.Wait()
			})
		}
		t.Run(tt.name, func(t *testing.T) { check(t, nil, nil) })
		t.Run(tt.name+", two runs", func(t *testing.T) { check(t, traced(1), traced(2)) })
	}
}

// A completion without an end is only for a call that the caller sent, and that its agent gave up.
func TestACompletionWithoutAnEnd(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t, shortGrace)
	c := f.agentLife("agent").connect(t)
	call, answer := c.call(`{}`, nil)
	complete := func(undelivered *bool) (journal.Step, error) {
		return calls.Complete(ctx, f.engine, f.project, f.run.ID, answer.Step.Seq, &calls.Completion{ClientCallID: call.ClientCallID, Undelivered: undelivered})
	}
	yes, no := true, false
	for _, undelivered := range []*bool{nil, &no} {
		_, err := complete(undelivered)
		require.ErrorIs(t, err, calls.ErrInvalidCall)
	}
	for range 2 {
		st, err := complete(&yes)
		require.NoError(t, err)
		assert.Equal(t, journal.StepStatusRunning, st.Status)
	}
	_, err := calls.Abandon(ctx, f.engine, f.project, f.run.ID, answer.Step.Seq, call.ClientCallID, nil)
	require.NoError(t, err)
	_, err = complete(&yes)
	require.ErrorIs(t, err, calls.ErrNotHeld)
}

// The recorded outcome of a write can be an error. It is on its way to the agent as a recorded
// result is, so the same write of another session waits, and gets it when the agent did not (#802).
// A shim from before that says nothing about it, and nothing waits for it.
func TestARecordedErrorHoldsUpTheOtherSession(t *testing.T) {
	t.Parallel()
	for _, undelivered := range []bool{false, true} {
		t.Run(fmt.Sprintf("undelivered %t", undelivered), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				first := f.agentLife("first").connect(t)
				call, answer := first.call(`{}`, nil)
				refused := "refused"
				first.end(call, &answer, calls.Completion{Error: &refused})
				first.die()
				time.Sleep(time.Second)

				agent := f.agentLife("agent")
				one, two := agent.connect(t), agent.connect(t)
				call, answer = one.call(`{}`, nil)
				require.Equal(t, calls.ActionDeny, answer.Action)
				assert.Equal(t, refused, answer.Reason)
				assert.True(t, answer.Recorded)
				time.AfterFunc(100*time.Millisecond, func() {
					one.end(call, &answer, calls.Completion{Error: &refused, Undelivered: &undelivered})
				})
				start := time.Now()
				_, again := two.call(`{}`, nil)
				wait := 100 * time.Millisecond
				if !undelivered {
					wait += 250 * time.Millisecond // the cancel can be on its way
				}
				assert.InDelta(t, wait, time.Since(start), float64(40*time.Millisecond))
				assert.Equal(t, undelivered, again.Recorded)
				if !undelivered {
					assert.Equal(t, calls.ActionExecute, again.Action, "the agent has the error, and wants a new write")
				}
			})
		})
	}
}

func TestARecordedErrorOfAnOldShimHoldsUpNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		first := f.agentLife("first").connect(t)
		call, answer := first.call(`{}`, nil)
		refused := "refused"
		first.end(call, &answer, calls.Completion{Error: &refused})
		first.die()
		time.Sleep(time.Second)

		agent := f.agentLife("agent")
		one, two := agent.connect(t), agent.connect(t)
		one.old = true
		_, answer = one.call(`{}`, nil)
		require.True(t, answer.Recorded)
		start := time.Now()
		_, again := two.call(`{}`, nil)
		assert.Equal(t, calls.ActionExecute, again.Action)
		assert.Zero(t, time.Since(start))
	})
}

// Equal writes that end one after another in another session hold up a write for a moment in all.
// A slow one that ended just now holds it up also when many equal ones began after it.
func TestTheWaitAfterEqualWrites(t *testing.T) {
	t.Parallel()
	t.Run("one after another", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newFixture(t, shortGrace)
			agent := f.agentLife("agent")
			one, two := agent.connect(t), agent.connect(t)
			for i := range 25 {
				call, answer := one.call(`{}`, nil)
				require.Equal(t, calls.ActionExecute, answer.Action)
				time.AfterFunc(10*time.Second+time.Duration(i)*240*time.Millisecond, func() {
					one.end(call, &answer, calls.Completion{Result: json.RawMessage(`1`)})
				})
			}
			time.Sleep(10 * time.Second)
			start := time.Now()
			_, answer := two.call(`{}`, nil)
			assert.Equal(t, calls.ActionExecute, answer.Action)
			assert.Less(t, time.Since(start), 1550*time.Millisecond)
			time.Sleep(10 * time.Second)
		})
	})
	t.Run("a slow one before many", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			f := newFixture(t, shortGrace)
			agent := f.agentLife("agent")
			one, two := agent.connect(t), agent.connect(t)
			slow, answer := one.call(`{}`, nil)
			for range 30 {
				two.write(t)
			}
			yes := true
			one.end(slow, &answer, calls.Completion{Result: json.RawMessage(`"slow"`)})
			time.AfterFunc(100*time.Millisecond, func() { one.end(slow, &answer, calls.Completion{Undelivered: &yes}) })
			_, again := two.call(`{}`, nil)
			assert.Equal(t, calls.ActionReplay, again.Action)
			assert.JSONEq(t, `"slow"`, string(again.Value))
		})
	})
}

// One session gets a recorded result, and is killed before continua knows whether the agent has it.
// The agent makes the call again in a session with another run, and gets the result. After that
// nothing waits any more.
func TestALostAnswerInAnotherRun(t *testing.T) {
	t.Parallel()
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprintf("an error %t", failed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				time.Sleep(time.Second)
				agent := f.agentLife("agent")
				agent.unfixed = true
				zero, one, two := agent.connect(t), agent.connect(t), agent.connect(t)
				two.call(`{"other":1}`, traced(2))
				call, answer := zero.call(`{}`, traced(1))
				yes, refused := true, "refused"
				end := calls.Completion{Result: json.RawMessage(`"once"`), Undelivered: &yes}
				if failed {
					end = calls.Completion{Error: &refused, Undelivered: &yes}
				}
				zero.end(call, &answer, end)
				time.Sleep(5 * time.Second)
				_, answer = one.call(`{}`, traced(1))
				one.die()
				call, again := two.call(`{}`, traced(2))
				assert.Equal(t, answer.Step.Seq, again.Step.Seq)
				if failed {
					assert.True(t, again.Recorded)
					assert.Equal(t, "This call did not run. This is the recorded error of an earlier equal call: refused", again.Reason)
				} else {
					assert.Equal(t, calls.ActionReplay, again.Action)
					assert.NotEmpty(t, again.Reason)
				}
				two.got(call, &again)
				time.Sleep(time.Second)
				start := time.Now()
				_, answer = two.call(`{}`, traced(2))
				assert.Equal(t, calls.ActionExecute, answer.Action)
				assert.Zero(t, time.Since(start))
			})
		})
	}
}

// A session wrote a recorded result for the agent, which cancelled the call before it read that. The
// same call in another session comes before the word of the cancel, and gets the result (#801). After
// CrossingWait it is a new write.
func TestARecordedResultThatCrossesTheCancel(t *testing.T) {
	t.Parallel()
	yes := true
	for _, runs := range []int{1, 2} {
		for _, age := range []time.Duration{0, 2100 * time.Millisecond, 2400 * time.Millisecond} {
			t.Run(fmt.Sprintf("%d runs, written %s ago", runs, age), func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					f := newFixture(t, shortGrace)
					time.Sleep(time.Second)
					agent := f.agentLife("agent")
					agent.unfixed = true
					zero, one, two := agent.connect(t), agent.connect(t), agent.connect(t)
					two.call(`{"other":1}`, traced(runs))
					call, answer := zero.call(`{}`, traced(1))
					zero.end(call, &answer, calls.Completion{Result: json.RawMessage(`"once"`), Undelivered: &yes})
					time.Sleep(5 * time.Second)
					call, answer = one.call(`{}`, traced(1))
					require.Equal(t, calls.ActionReplay, answer.Action)
					one.got(call, &answer)
					time.Sleep(age)
					time.AfterFunc(200*time.Millisecond, func() {
						one.end(call, &answer, calls.Completion{Result: answer.Value, Undelivered: &yes})
					})
					start := time.Now()
					_, again := two.call(`{}`, traced(runs))
					if age > calls.CrossingWait+250*time.Millisecond {
						assert.Equal(t, calls.ActionExecute, again.Action)
						assert.Zero(t, time.Since(start))
					} else {
						assert.Equal(t, calls.ActionReplay, again.Action)
						assert.Equal(t, answer.Step.Seq, again.Step.Seq)
					}
					time.Sleep(time.Second)
				})
			})
		}
	}
}

// Three sessions make the same write one after the other. A write that began after the third call came is
// no cancelled one that the third repeats, so its end holds nothing up.
func TestAWriteThatBeganLaterHoldsNothingUp(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		time.Sleep(time.Second)
		agent := f.agentLife("agent")
		one, two, three := agent.connect(t), agent.connect(t), agent.connect(t)
		write := func(c *connection) {
			call, answer := c.call(`{}`, nil)
			assert.Equal(t, calls.ActionExecute, answer.Action)
			c.end(call, &answer, calls.Completion{Result: json.RawMessage(`"ran"`), AnswerFollows: true})
			c.got(call, &answer)
		}
		write(one)
		go write(two) // waits for the word about the first one
		time.Sleep(100 * time.Millisecond)
		start := time.Now()
		write(three)
		assert.Equal(t, 250*time.Millisecond, time.Since(start).Round(10*time.Millisecond))
		synctest.Wait()
	})
}

// A session cancels its write, and the agent makes it again in a session with another run. The many
// equal writes of a newer run do not hide the first one.
func TestACancelledWriteAndManyInAnotherRun(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		time.Sleep(time.Second)
		agent := f.agentLife("agent")
		agent.unfixed = true
		one, two, three := agent.connect(t), agent.connect(t), agent.connect(t)
		for i, c := range []*connection{one, two, three} {
			c.call(`{"other":1}`, traced(i+1))
		}
		for range 25 {
			two.write(t)
		}
		time.Sleep(2 * time.Second)
		call, answer := one.call(`{}`, nil)
		require.Equal(t, calls.ActionExecute, answer.Action)
		yes := true
		time.AfterFunc(50*time.Millisecond, func() { one.end(call, &answer, calls.Completion{Undelivered: &yes}) })
		time.AfterFunc(400*time.Millisecond, func() {
			one.end(call, &answer, calls.Completion{Result: json.RawMessage(`"once"`), Undelivered: &yes})
		})
		_, again := three.call(`{}`, nil)
		require.Equal(t, calls.ActionReplay, again.Action)
		assert.Equal(t, answer.Step.RunID, again.Step.RunID)
		time.Sleep(time.Second)
	})
}

// The connection of a session moves to the run of a trace while its write runs in the first run.
// The agent cancels that write, and makes it again in another session before continua knows.
func TestACancelledWriteInARunThatItsSessionLeft(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		time.Sleep(time.Second)
		agent := f.agentLife("agent")
		agent.unfixed = true
		one, two := agent.connect(t), agent.connect(t)
		call, answer := one.call(`{}`, nil)
		_, moved := one.call(`{"other":1}`, traced(1))
		require.NotEqual(t, answer.Step.RunID, moved.Step.RunID)
		time.Sleep(time.Second)
		yes := true
		time.AfterFunc(50*time.Millisecond, func() { one.end(call, &answer, calls.Completion{Undelivered: &yes}) })
		time.AfterFunc(400*time.Millisecond, func() {
			one.end(call, &answer, calls.Completion{Result: json.RawMessage(`"once"`), Undelivered: &yes})
		})
		_, again := two.call(`{}`, nil)
		assert.Equal(t, calls.ActionReplay, again.Action)
		time.Sleep(time.Second)
	})
}

// After a restart of the server nobody knows whether the session of a write in another run still
// lives. An equal write waits for that without a busy loop, in which the time of this test would
// stand still.
func TestAWriteInAnotherRunAfterARestart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		time.Sleep(time.Second)
		agent := f.agentLife("agent")
		agent.unfixed = true
		one, two := agent.connect(t), agent.connect(t)
		one.call(`{}`, traced(1))
		two.call(`{"other":1}`, traced(2))
		f.engine.Close()
		f.engine = supervisor.New(f.db, 3*time.Second)
		t.Cleanup(f.engine.Close)
		detach, err := f.engine.Attach(context.Background(), two.id)
		require.NoError(t, err)
		t.Cleanup(detach)
		start := time.Now()
		_, again := two.call(`{}`, traced(2))
		assert.Equal(t, calls.ActionWait, again.Action, "the first session is gone, and its write is in doubt")
		assert.InDelta(t, 3*time.Second, time.Since(start), float64(100*time.Millisecond))
	})
}

// A session knows what became of its own calls, so an agent with one session never waits.
func TestAnUnreadResultDoesNotHoldUpItsOwnSession(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		first := f.agentLife("first").connect(t)
		first.write(t)
		first.die()
		time.Sleep(time.Second)
		c := f.agentLife("agent").connect(t)
		start := time.Now()
		_, answer := c.call(`{}`, nil)
		require.Equal(t, calls.ActionReplay, answer.Action)
		_, answer = c.call(`{}`, nil)
		assert.Equal(t, calls.ActionExecute, answer.Action)
		assert.Zero(t, time.Since(start))
	})
}

// Two sessions of one agent at the same time both run their calls.
func TestTwoSessionsOfOneAgent(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		agent := f.agentLife("agent")
		one, two := agent.connect(t), agent.connect(t)
		_, answer := one.call(`{}`, nil)
		assert.Equal(t, calls.ActionExecute, answer.Action)
		_, answer = two.call(`{}`, nil)
		assert.Equal(t, calls.ActionExecute, answer.Action)
	})
}

// An agent lives while one of its sessions does, so another agent gets none of its results. One
// that ends a moment later counts as gone: the server sees the sessions of a dead process end
// one by one.
func TestAnAgentLivesInItsOtherSession(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name string
		ends time.Duration
		want calls.Action
	}{
		{"lives", time.Hour, calls.ActionExecute},
		{"ends", 100 * time.Millisecond, calls.ActionReplay},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				first := f.agentLife("first")
				other := first.connect(t)
				one := first.connect(t)
				one.write(t)
				one.die()
				timer := time.AfterFunc(tt.ends, other.die)
				defer timer.Stop()
				assert.Equal(t, tt.want, f.agentLife("second").connect(t).write(t).Action)
			})
		})
	}
}

// When a shim cannot tell whether the agent before it is its own, no result comes in silence:
// the call is denied first.
func TestAnAgentThatCanBeTheOneBefore(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name          string
		first, second string
		sure          bool
	}{
		{name: "one parent", first: "parent", second: "parent"},
		{name: "unknown", first: calls.UnknownAgent, second: calls.UnknownAgent},
		{name: "unknown before", first: calls.UnknownAgent, second: "second"},
		{name: "unknown after", first: "first", second: calls.UnknownAgent},
		{name: "two parents", first: "first", second: "second", sure: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				first := &life{f: f, pass: "1", group: tt.first}
				c := first.connect(t)
				c.write(t)
				c.write(t)
				c.die()
				second := &life{f: f, pass: "2", group: tt.second}
				if tt.sure {
					assert.Equal(t, calls.ActionReplay, second.connect(t).write(t).Action)
					return
				}
				for range 2 {
					denied, answer := second.connect(t).call(`{}`, nil)
					assert.Equal(t, calls.ActionDeny, answer.Action)
					assert.True(t, strings.HasSuffix(answer.Reason, calls.MakeAgain), answer.Reason)
					again, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, denied)
					require.NoError(t, err)
					assert.Equal(t, answer.Reason, again.Reason)
					answer = second.connect(t).write(t)
					assert.Equal(t, calls.ActionReplay, answer.Action)
					assert.NotEmpty(t, answer.Reason)
				}
				assert.Equal(t, calls.ActionExecute, second.connect(t).write(t).Action)
			})
		})
	}
}

// On Windows each session is a pass of its own, of the unknown agent. A write that an earlier
// session ran is denied in each new session, and only the session that was denied gets the
// result. The agent hears both.
func TestAPassForEachSession(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		session := func(n int) *connection {
			return (&life{f: f, pass: fmt.Sprint("session ", n), group: calls.UnknownAgent}).connect(t)
		}
		first := session(1)
		first.write(t)
		first.die()
		for n := 2; n <= 3; n++ {
			c := session(n)
			_, answer := c.call(`{}`, nil)
			assert.Equal(t, calls.ActionDeny, answer.Action)
			assert.Contains(t, answer.Reason, "An equal call in this MCP session gets the recorded result, and one in a new session can be denied again.")
			assert.Equal(t, calls.ActionReplay, c.write(t).Action)
			c.die()
		}
	})
}

// An agent life can open a session for each call, and send a trace on some calls only. Its
// sessions still share one run (#735), so a restart that sends the trace again finds each of
// its writes there, and runs none of them again.
func TestALifeWithATraceOnSomeCalls(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		time.Sleep(time.Second) // the server sees the end of a session at once
		writes := []struct {
			args  string
			trace *calls.TraceContext
		}{{`"a"`, traced(1)}, {`"b"`, nil}, {`"c"`, traced(1)}, {`"d"`, nil}}
		use := func(l *life, args string, tc *calls.TraceContext) calls.Answer {
			c := l.connect(t)
			defer c.die()
			call, answer := c.call(args, tc)
			if answer.Action == calls.ActionExecute {
				c.end(call, &answer, calls.Completion{Result: json.RawMessage(args)})
			}
			return answer
		}
		first := &life{f: f, pass: "first", group: "first", unfixed: true}
		run := use(first, writes[0].args, writes[0].trace).Step.RunID
		for _, call := range writes[1:] {
			answer := use(first, call.args, call.trace)
			assert.Equal(t, calls.ActionExecute, answer.Action)
			assert.Equal(t, run, answer.Step.RunID, call.args)
		}
		second := &life{f: f, pass: "second", group: "second", unfixed: true}
		for _, call := range writes {
			answer := use(second, call.args, call.trace)
			assert.Equal(t, calls.ActionReplay, answer.Action, call.args)
			assert.Equal(t, run, answer.Step.RunID, call.args)
			assert.JSONEq(t, call.args, string(answer.Value))
		}
	})
}

// A life sends trace A, then a new trace B. The next life sends the same traces, but waits
// more than the idle time before B. B finds the run of its write by the trace, also when the
// first life sent it in the session of A, and the write does not run again (#735). A new
// session whose first call has B starts a run for B; the session of A keeps B in its run.
func TestANewTraceAfterTheIdleTimeOfTheNextLife(t *testing.T) {
	t.Parallel()
	for _, perCall := range []bool{false, true} {
		t.Run(fmt.Sprintf("a session for each call %t", perCall), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				ran := map[string]int{}
				live := func(l *life, wait bool) (runs []uuid.UUID) {
					var c *connection
					for i, tc := range []*calls.TraceContext{traced(901), traced(902)} {
						if i == 1 && wait {
							time.Sleep(idle + time.Second)
						}
						if c == nil || perCall {
							if c != nil {
								c.die()
							}
							c = l.connect(t)
						}
						args := fmt.Sprintf(`{"k":%d}`, i)
						call, answer := c.call(args, tc)
						if answer.Action == calls.ActionExecute {
							ran[args]++
							c.end(call, &answer, calls.Completion{Result: json.RawMessage(`"ok"`)})
						}
						runs = append(runs, answer.Step.RunID)
					}
					c.die()
					return runs
				}
				first := live(&life{f: f, pass: "one", group: "one", unfixed: true}, false)
				assert.Equal(t, perCall, first[0] != first[1])
				assert.Equal(t, first, live(&life{f: f, pass: "two", group: "two", unfixed: true}, true))
				assert.Equal(t, map[string]int{`{"k":0}`: 1, `{"k":1}`: 1}, ran)
			})
		})
	}
}

// A new life whose first call has no trace has no run to find, and starts one: without
// `continua run` or a trace, a new agent process is new work. A new life that the server
// cannot tell from the earlier one, because they have one parent, finds the run by the trace,
// and is denied before it gets the recorded result.
func TestTheFirstCallOfANewLife(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		time.Sleep(time.Second) // the server sees the end of a session at once
		write := func(c *connection, args string, tc *calls.TraceContext) calls.Answer {
			call, answer := c.call(args, tc)
			if answer.Action == calls.ActionExecute {
				c.end(call, &answer, calls.Completion{Result: json.RawMessage(args)})
			}
			return answer
		}
		c := (&life{f: f, pass: "first", group: "parent", unfixed: true}).connect(t)
		untraced := write(c, `"a"`, nil)
		withTrace := write(c, `"b"`, traced(7))
		require.Equal(t, calls.ActionExecute, withTrace.Action)
		c.die()

		c = (&life{f: f, pass: "second", group: "second", unfixed: true}).connect(t)
		answer := write(c, `"a"`, nil)
		assert.Equal(t, calls.ActionExecute, answer.Action)
		assert.NotEqual(t, untraced.Step.RunID, answer.Step.RunID)
		c.die()

		sibling := &life{f: f, pass: "sibling", group: "parent", unfixed: true}
		c = sibling.connect(t)
		answer = write(c, `"b"`, traced(7))
		assert.Equal(t, calls.ActionDeny, answer.Action, "it can be the first life")
		c.die()
		answer = write(sibling.connect(t), `"b"`, traced(7))
		assert.Equal(t, calls.ActionReplay, answer.Action)
		assert.Equal(t, withTrace.Step.RunID, answer.Step.RunID)
		assert.JSONEq(t, `"b"`, string(answer.Value))
	})
}

// Without `continua run` the sessions of one agent life share the run of the first one (#735).
// A write that the life wants again runs again there, and a write in doubt is found there.
func TestTheSessionsOfAnAgentWithoutAFixedRun(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		time.Sleep(time.Second) // the server sees the end of a session at once
		session := func(id string) *connection {
			group := "agent"
			c := f.connect(t, &journal.Executor{ID: id, CaptureGroup: &group})
			c.pass = "agent"
			return c
		}
		one := session("1")
		first := one.write(t)
		call, lost := one.call(`"other"`, nil)
		one.die()
		second := session("2").write(t)
		assert.Equal(t, calls.ActionExecute, second.Action)
		assert.Equal(t, first.Step.RunID, second.Step.RunID)

		_, retry := session("3").call(`"other"`, nil)
		assert.Equal(t, calls.ActionWait, retry.Action)
		assert.Equal(t, lost.Step.RunID, retry.Step.RunID)
		one.end(call, &lost, calls.Completion{Result: json.RawMessage(`"late"`)})
		four := session("4")
		call, retry = four.call(`"other"`, nil)
		assert.Equal(t, calls.ActionReplay, retry.Action)
		four.got(call, &retry)
		_, retry = session("5").call(`"other"`, nil)
		assert.Equal(t, calls.ActionExecute, retry.Action)
	})
}

// A session whose run is idle joins the newer run that another session of its agent life
// started after the idle time, and does not start a third one (#735).
func TestAnIdleSessionJoinsTheNewestRunOfItsLife(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, shortGrace)
		l := &life{f: f, pass: "agent", group: "agent", unfixed: true}
		idler := l.connect(t)
		first := idler.write(t)
		time.Sleep(idle + time.Second)
		_, second := l.connect(t).call(`"b"`, nil)
		assert.NotEqual(t, first.Step.RunID, second.Step.RunID)
		_, third := idler.call(`"c"`, nil)
		assert.Equal(t, calls.ActionExecute, third.Action)
		assert.Equal(t, second.Step.RunID, third.Step.RunID)
	})
}

// The capture group of a run is the agent that made it. One that nobody knows is no group.
func TestARunOfAnUnknownAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	group := calls.UnknownAgent
	answer := f.connect(t, &journal.Executor{ID: "shim", CaptureGroup: &group}).write(t)
	f.run.ID = answer.Step.RunID
	assert.Nil(t, f.detail(t).CaptureGroup)
}

// sessionMode is how the agents of sessionModel live.
type sessionMode struct {
	name string
	// agents work at the same time, and each can die and start again up to restarts times.
	agents, restarts int
	// open is how many sessions an agent has at once. 0 is one new session for each call.
	open int
	// parent is true when a new agent process cannot be told from the last one.
	parent bool
	// traces gives the first call of an agent, and some later ones, the trace of the agent, in
	// place of a fixed run. idle lets time pass between the calls.
	traces, idle bool
	// unfixed is a session for each call without a fixed run and without a trace, as on
	// Windows. lost loses answers of begins, which the shim then sends again.
	unfixed, lost bool
	// cancel lets the agent cancel a write that runs, and make it again in any session.
	cancel bool
	// runs gives each session a trace of its own on its first call, and on some later ones.
	runs bool
}

// sessionModel runs programs of equal writes in agents whose sessions end at any moment, and
// counts the writes that they want, that go upstream, and that are denied.
type sessionModel struct {
	t              *testing.T
	f              *fixture
	mode           sessionMode
	random         *rand.Rand
	want, upstream map[string]int
	denied         int
	late           []func()
	log            []string
}

// sessionAgent is one agent, through all its lives.
type sessionAgent struct {
	life
	name     string
	program  map[string]int
	lives    int
	sessions []*session
	trace    *calls.TraceContext

	// todo has the writes that this life still wants, and ran those that it ran itself.
	todo, ran map[string]int
	// told counts the results and the denials that it got.
	told map[string]int
	// got has the steps whose outcome it got, and owed those that it was denied for, or whose
	// answer did not reach it.
	got, owed map[string]bool
	called    bool
}

type session struct {
	*connection
	flying []*flyingCall
	// held is when the server has the ends of the cancelled calls: until then the shim makes no
	// other call.
	held time.Time
	// trace is nil, or on some calls of the session.
	trace  *calls.TraceContext
	called bool
}

// flyingCall is a call without an answer for its agent.
type flyingCall struct {
	*calls.Call
	key    string
	answer calls.Answer
	// result is nil before the call went upstream.
	result json.RawMessage
}

func stepID(a *calls.Answer) string { return fmt.Sprint(a.Step.RunID, "#", a.Step.Seq) }

func (m *sessionModel) logf(format string, args ...any) {
	m.log = append(m.log, fmt.Sprintf(format, args...))
}

func (m *sessionModel) require(ok bool, rule string, args ...any) {
	if !ok {
		m.t.Helper()
		m.t.Fatalf("%s\nwanted %v\n%s", fmt.Sprintf(rule, args...), m.want, strings.Join(m.log, "\n"))
	}
}

func (m *sessionModel) chance(oneIn int) bool { return m.random.IntN(oneIn) == 0 }

// TestRandomSessionsRunEachWriteOnce checks the promise of the call protocol for agents with
// many MCP sessions (#584): no write runs more often than the agents want it, an agent that
// wants one more gets it or is told that it did not run, and no result comes twice.
func TestRandomSessionsRunEachWriteOnce(t *testing.T) {
	t.Parallel()
	for _, mode := range []sessionMode{
		{name: "a session for each call", agents: 1, restarts: 3},
		{name: "sessions at the same time", agents: 1, restarts: 3, open: 3},
		{name: "sessions at the same time, and cancels", agents: 1, restarts: 3, open: 3, cancel: true},
		{name: "sessions at the same time with a run each, and cancels", unfixed: true, agents: 1, open: 3, cancel: true, runs: true},
		{name: "two agents", agents: 2, restarts: 2, open: 2},
		{name: "two agents with a session for each call", agents: 2, restarts: 2},
		{name: "agents that cannot be told apart", agents: 1, restarts: 3, open: 2, parent: true},
		{name: "a trace for some calls, and idle time", agents: 1, restarts: 3, open: 1, traces: true, idle: true},
		{name: "a trace for some calls, and lost answers", agents: 1, restarts: 3, open: 1, traces: true, lost: true},
		// The sessions of one life share its run (#735): a trace on some of the calls would split it.
		{name: "a session for each call, and a trace for some calls", agents: 1, restarts: 3, traces: true},
		{name: "sessions at the same time, and a trace for some calls", agents: 1, restarts: 3, open: 2, traces: true},
		{name: "two agents, each with a trace for some calls", agents: 2, restarts: 2, traces: true},
		// Without a fixed run each start of the agent is a new run, which runs its writes again.
		{name: "no fixed run, and lost answers", unfixed: true, lost: true, agents: 1},
		{name: "no fixed run, sessions at the same time, and lost answers", unfixed: true, lost: true, agents: 1, open: 2},
	} {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				f.exec(t, "PRAGMA synchronous = OFF")
				for seed := range modelSeeds(t) {
					run, err := calls.CreateRun(context.Background(), f.engine, f.newRun(), nil)
					require.NoError(t, err)
					f.run = run
					m := &sessionModel{
						t: t, f: f, mode: mode, random: rand.New(rand.NewPCG(seed, 584)),
						want: map[string]int{}, upstream: map[string]int{},
					}
					m.logf("seed %d", seed)
					m.run(int(seed))
				}
			})
		})
	}
}

func (m *sessionModel) run(seed int) {
	var agents []*sessionAgent
	for i := range m.mode.agents {
		a := &sessionAgent{name: fmt.Sprintf("%d-%d", seed, i), program: map[string]int{}, trace: traced(seed*10 + i + 1)}
		for range 1 + m.random.IntN(6) {
			key := fmt.Sprint(m.random.IntN(2))
			a.program[key]++
			m.want[key]++
		}
		m.start(a)
		agents = append(agents, a)
	}
	for len(agents) > 0 {
		i := m.random.IntN(len(agents))
		if m.step(agents[i]) {
			agents = slices.Delete(agents, i, i+1)
		}
		if len(m.late) > 0 && m.chance(6) {
			j := m.random.IntN(len(m.late))
			m.late[j]()
			m.late = slices.Delete(m.late, j, j+1)
		}
		time.Sleep(time.Duration(m.random.IntN(100)) * time.Millisecond)
	}
	for _, arrive := range m.late {
		arrive()
	}
	if m.mode.agents > 1 {
		return // an agent gets the results of another one that has no session at the moment
	}
	wanted, sent := 0, 0
	for key, n := range m.want {
		wanted, sent = wanted+n, sent+m.upstream[key]
	}
	m.require(sent+m.denied >= wanted, "%d writes are wanted, %d were sent and %d denied", wanted, sent, m.denied)
}

// start begins a life of the agent, which makes its program from the start.
func (m *sessionModel) start(a *sessionAgent) {
	a.lives++
	a.life = life{f: m.f, pass: fmt.Sprintf("%s-%d", a.name, a.lives), group: a.name, unfixed: m.mode.unfixed || m.mode.traces}
	if !m.mode.parent {
		a.group = a.pass
	}
	a.todo, a.ran, a.told = map[string]int{}, map[string]int{}, map[string]int{}
	for key, n := range a.program {
		a.todo[key] = n
	}
	a.got, a.owed, a.called, a.sessions = map[string]bool{}, map[string]bool{}, false, nil
	m.logf("%s starts", a.pass)
}

// step does one thing of the agent, and reports whether the agent is done.
func (m *sessionModel) step(a *sessionAgent) (done bool) {
	flying := slices.ContainsFunc(a.sessions, func(s *session) bool { return len(s.flying) > 0 })
	left := 0
	for _, n := range a.todo {
		left += n
	}
	switch {
	case left == 0 && !flying:
		for key, n := range a.program {
			m.require(a.ran[key]+a.told[key] >= n, "%s wants write %s %d times, ran it %d times and was told %d times", a.pass, key, n, a.ran[key], a.told[key])
		}
		m.end(a)
		return true
	case a.lives <= m.mode.restarts && m.chance(12):
		m.logf("%s dies", a.pass)
		m.end(a)
		m.start(a)
	case len(a.sessions) > 0 && m.chance(8):
		i := m.random.IntN(len(a.sessions))
		m.logf("%s ends", a.sessions[i].id)
		m.endSession(a, a.sessions[i])
		a.sessions = slices.Delete(a.sessions, i, i+1)
	case flying && m.mode.cancel && m.chance(3):
		m.cancel(a)
	case flying && m.chance(2):
		m.move(a)
	case left > 0:
		m.call(a)
	}
	return false
}

func (m *sessionModel) end(a *sessionAgent) {
	for _, s := range a.sessions {
		m.endSession(a, s)
	}
}

// session returns a session of the agent for a call.
func (m *sessionModel) session(a *sessionAgent) *session {
	if m.mode.open > 0 && len(a.sessions) > 0 && (len(a.sessions) == m.mode.open || m.chance(2)) {
		return a.sessions[m.random.IntN(len(a.sessions))]
	}
	s := &session{connection: a.connect(m.t)}
	if m.mode.runs {
		s.otherRuns = m.mode.open
		s.trace = &calls.TraceContext{Traceparent: "00-" + strings.ReplaceAll(uuid.NewString(), "-", "") + "-00f067aa0ba902b7-01"}
	}
	if m.mode.lost {
		s.lose = func() bool {
			if m.chance(4) {
				m.logf("the answer of a begin is lost")
				return true
			}
			return false
		}
	}
	a.sessions = append(a.sessions, s)
	return s
}

// call makes a write that the agent wants.
func (m *sessionModel) call(a *sessionAgent) {
	key := "0"
	if a.todo[key] == 0 || a.todo["1"] > 0 && m.chance(2) {
		key = "1"
	}
	s := m.session(a)
	var tc *calls.TraceContext
	if s.trace != nil && (!s.called || m.chance(2)) {
		tc = s.trace
	}
	s.called = true
	if m.mode.traces && (!a.called || m.chance(3)) {
		tc = a.trace
	}
	a.called = true
	if m.mode.idle && m.chance(4) {
		m.logf("idle")
		time.Sleep(idle)
	}
	time.Sleep(time.Until(s.held))
	synctest.Wait()
	call, answer := s.call(key, tc)
	m.logf("%s write %s: %s step %d %s %s", call.ClientCallID, key, answer.Action, answer.Step.Seq, answer.Value, answer.Reason)
	a.todo[key]--
	step := stepID(&answer)
	switch answer.Action {
	case calls.ActionExecute:
		s.flying = append(s.flying, &flyingCall{Call: call, key: key, answer: answer})
	case calls.ActionDeny, calls.ActionWait:
		// The shim refuses a call that waits on a gate: for the agent it is a denial.
		m.require(answer.Action == calls.ActionDeny || answer.Gate != nil && answer.Gate.Kind == journal.GateKindInDoubt, "write %s waits on a gate %+v", key, answer.Gate)
		m.denied++
		a.owed[step] = true
		a.told[key]++
		if m.chance(2) {
			a.todo[key]++ // the agent tries again
		}
	case calls.ActionReplay:
		m.require(strings.HasPrefix(string(answer.Value), `"`+key+" "), "write %s got the result %s", key, answer.Value)
		m.require(a.owed[step] || !a.got[step], "%s got step %s twice", a.pass, step)
		m.require(a.owed[step] || a.ran[key] == 0, "%s ran write %s itself, and this one is dropped", a.pass, key)
		m.require(a.owed[step] == (answer.Reason != ""), "the agent can have wanted a new write, and hears: %q", answer.Reason)
		m.require(a.owed[step] || !m.mode.parent, "%s can have step %s, and is not told", a.pass, step)
		if m.chance(5) {
			m.logf("its session ends first")
			gone := true
			s.end(call, &answer, calls.Completion{Result: answer.Value, Undelivered: &gone})
			a.owed[step] = true
			a.todo[key]++
			m.endSession(a, s)
			a.sessions = slices.DeleteFunc(a.sessions, func(other *session) bool { return other == s })
			return
		}
		s.got(call, &answer)
		a.got[step], a.owed[step] = true, false
		a.told[key]++
	}
	if m.mode.open == 0 && answer.Action != calls.ActionExecute {
		m.endSession(a, s)
		a.sessions = slices.DeleteFunc(a.sessions, func(other *session) bool { return other == s })
	}
}

// move sends a call upstream, or brings its result to the agent.
func (m *sessionModel) move(a *sessionAgent) {
	for _, s := range a.sessions {
		if len(s.flying) == 0 {
			continue
		}
		c := s.flying[0]
		if c.result == nil {
			m.send(c)
			return
		}
		s.flying = s.flying[1:]
		s.end(c.Call, &c.answer, calls.Completion{Result: c.result})
		m.logf("%s has its result", c.ClientCallID)
		a.ran[c.key]++
		a.got[stepID(&c.answer)] = true
		if m.mode.open == 0 {
			m.endSession(a, s)
			a.sessions = slices.DeleteFunc(a.sessions, func(other *session) bool { return other == s })
		}
		return
	}
}

// cancel cancels a write that runs, and the agent wants it again. The session says so before the
// end of the write, or a moment after the end that it took for one that the agent gets.
func (m *sessionModel) cancel(a *sessionAgent) {
	for _, s := range a.sessions {
		if len(s.flying) == 0 {
			continue
		}
		c := s.flying[0]
		if c.result == nil {
			m.send(c)
		}
		s.flying = s.flying[1:]
		m.logf("%s is cancelled", c.ClientCallID)
		a.todo[c.key]++
		a.owed[stepID(&c.answer)] = true
		yes, no, lost := true, false, "lost"
		say := func(ms int, end calls.Completion) {
			after := time.Duration(ms) * time.Millisecond
			if until := time.Now().Add(after); until.After(s.held) {
				s.held = until
			}
			time.AfterFunc(after, func() { s.end(c.Call, &c.answer, end) })
		}
		word := m.random.IntN(200)
		switch m.random.IntN(3) {
		case 0:
			say(word, calls.Completion{Undelivered: &yes})
			say(word+m.random.IntN(700), calls.Completion{Result: c.result, Undelivered: &yes})
		case 1:
			say(word, calls.Completion{Undelivered: &yes})
			say(700, calls.Completion{Error: &lost, OutcomeUnknown: true, Undelivered: &yes})
		case 2:
			s.end(c.Call, &c.answer, calls.Completion{Result: c.result, Undelivered: &no})
			say(word, calls.Completion{Undelivered: &yes})
		}
		return
	}
}

func (m *sessionModel) send(c *flyingCall) {
	m.upstream[c.key]++
	c.result = json.RawMessage(fmt.Sprintf("%q", fmt.Sprintf("%s run %d", c.key, m.upstream[c.key])))
	m.logf("%s goes upstream: write %s runs the %d. time", c.ClientCallID, c.key, m.upstream[c.key])
	m.require(m.upstream[c.key] <= m.want[c.key], "write %s ran too often", c.key)
}

// endSession ends a session. The agent makes the calls again that have no answer. Their
// results can arrive before the server sees the end, later, or never.
func (m *sessionModel) endSession(a *sessionAgent, s *session) {
	gone := true
	for _, c := range s.flying {
		a.todo[c.key]++
		a.owed[stepID(&c.answer)] = true
		if c.result == nil {
			continue // the call never goes upstream, and nobody knows that
		}
		arrive := func(undelivered *bool) {
			s.end(c.Call, &c.answer, calls.Completion{Result: c.result, Undelivered: undelivered})
			m.logf("the result of %s arrives, and the agent does not get it", c.ClientCallID)
		}
		switch m.random.IntN(3) {
		case 0:
			arrive(&gone)
		case 1:
			m.late = append(m.late, func() { arrive(nil) })
		}
	}
	s.flying = nil
	s.die()
}
