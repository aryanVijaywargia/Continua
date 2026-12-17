package calls_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/calls"
	"github.com/continua-ai/continua/internal/engine/journal"
)

// life is one agent process, which can open many MCP sessions in the fixed run of f.
type life struct {
	f *fixture
	// pass is the life, and group what its shims know about the agent.
	pass, group string
	sessions    int
}

func (l *life) connect(t *testing.T) *connection {
	t.Helper()
	l.sessions++
	c := l.f.connect(t, &journal.Executor{
		ID: fmt.Sprintf("%s session %d", l.pass, l.sessions), RunID: &l.f.run.ID, CaptureGroup: &l.group,
	})
	c.pass = l.pass
	return c
}

// agentLife is an agent process that its shims can tell from each other one.
func (f *fixture) agentLife(name string) *life { return &life{f: f, pass: name, group: name} }

// write makes the call {} in a session, and completes it when it runs.
func (c *connection) write(t *testing.T) calls.Answer {
	t.Helper()
	call, answer := c.call(`{}`, nil)
	if answer.Action == calls.ActionExecute {
		c.end(call, &answer, calls.Completion{Result: json.RawMessage(fmt.Sprintf("%q", call.ClientCallID))})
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
		{name: "no result", want: []calls.Action{calls.ActionDeny, calls.ActionDeny}},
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

// Without `continua run` each session has its own run. A write in doubt is still found there.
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
		assert.NotEqual(t, first.Step.RunID, second.Step.RunID)

		_, retry := session("3").call(`"other"`, nil)
		assert.Equal(t, calls.ActionDeny, retry.Action)
		assert.Equal(t, lost.Step.RunID, retry.Step.RunID)
		one.end(call, &lost, calls.Completion{Result: json.RawMessage(`"late"`)})
		_, retry = session("4").call(`"other"`, nil)
		assert.Equal(t, calls.ActionReplay, retry.Action)
		_, retry = session("5").call(`"other"`, nil)
		assert.Equal(t, calls.ActionExecute, retry.Action)
	})
}

// The capture group of a run is the agent that made it. One that nobody knows is no group.
func TestARunOfAnUnknownAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	group := calls.UnknownAgent
	answer := f.connect(t, &journal.Executor{ID: "shim", CaptureGroup: &group}).write(t)
	f.run.ID = answer.Step.RunID
	assert.Nil(t, f.detail(t).Run.CaptureGroup)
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
		{name: "two agents", agents: 2, restarts: 2, open: 2},
		{name: "two agents with a session for each call", agents: 2, restarts: 2},
		{name: "agents that cannot be told apart", agents: 1, restarts: 3, open: 2, parent: true},
		{name: "a trace for some calls, and idle time", agents: 1, restarts: 3, open: 1, traces: true, idle: true},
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
	a.life = life{f: m.f, pass: fmt.Sprintf("%s-%d", a.name, a.lives), group: a.name}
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
	case len(a.sessions) > 0 && m.chance(8) && !m.mode.traces:
		i := m.random.IntN(len(a.sessions))
		m.logf("%s ends", a.sessions[i].id)
		m.endSession(a, a.sessions[i])
		a.sessions = slices.Delete(a.sessions, i, i+1)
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
	var s *session
	if m.mode.traces {
		c := m.f.connect(m.t, &journal.Executor{ID: a.pass, CaptureGroup: &a.group})
		c.pass = a.pass
		s = &session{connection: c}
	} else {
		s = &session{connection: a.life.connect(m.t)}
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
	if m.mode.traces && (!a.called || m.chance(3)) {
		tc = a.trace
	}
	a.called = true
	if m.mode.idle && m.chance(4) {
		m.logf("idle")
		time.Sleep(idle)
	}
	call, answer := s.connection.call(key, tc)
	m.logf("%s write %s: %s step %d %s %s", call.ClientCallID, key, answer.Action, answer.Step.Seq, answer.Value, answer.Reason)
	a.todo[key]--
	step := stepID(&answer)
	switch answer.Action {
	case calls.ActionExecute:
		s.flying = append(s.flying, &flyingCall{Call: call, key: key, answer: answer})
	case calls.ActionDeny:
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
			s.connection.end(call, &answer, calls.Completion{Result: answer.Value, Undelivered: &gone})
			a.owed[step] = true
			a.todo[key]++
			if !m.mode.traces {
				m.endSession(a, s)
				a.sessions = slices.DeleteFunc(a.sessions, func(other *session) bool { return other == s })
			}
			return
		}
		a.got[step], a.owed[step] = true, false
		a.told[key]++
	case calls.ActionWait:
		m.require(false, "no call waits")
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
		s.connection.end(c.Call, &c.answer, calls.Completion{Result: c.result})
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
			s.connection.end(c.Call, &c.answer, calls.Completion{Result: c.result, Undelivered: undelivered})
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

// modelSeeds returns the number of seeds of a random test. CONTINUA_MODEL_SEEDS sets it, for a
// long run after a change of the rules.
func modelSeeds(t *testing.T) uint64 {
	t.Helper()
	v := os.Getenv("CONTINUA_MODEL_SEEDS")
	if v == "" {
		return 20
	}
	n, err := strconv.ParseUint(v, 10, 64)
	require.NoError(t, err)
	return n
}
