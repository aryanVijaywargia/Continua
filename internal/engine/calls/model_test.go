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

	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/engine/calls"
	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/supervisor"
)

// modelMode is what can happen to the calls of a program besides the death of its passes.
type modelMode struct {
	name string
	// retries is how often the agent makes a denied call again.
	retries int
	// late delivers results after the pass that made the call is dead, and back first
	// attaches the executor of such a call again.
	late, back bool
	// resend delivers old requests again.
	resend bool
	// restart starts the server again between passes.
	restart bool
	// slow lets the server see the death of a pass only when the next one is at work.
	slow bool
}

// modelItem is one call of the program. id names its effect on the upstream.
type modelItem struct {
	id   string
	args string
	// step is the name of an SDK step. The other calls are of a tool.
	step string
	read bool
}

// modelCall is a call that a pass made.
type modelCall struct {
	*calls.Call
	item   modelItem
	seq    int64
	action calls.Action
	value  string // the result of the upstream, once it ran
}

// model runs a random program again and again, as an agent that is started again after
// each death, and counts what reaches the upstream.
type model struct {
	t       *testing.T
	f       *fixture
	mode    modelMode
	random  *rand.Rand
	program []modelItem
	// volatile puts the number of the pass into the arguments of the SDK steps, as a
	// program does that sends the time.
	volatile bool
	// ran counts the calls that went upstream, and want is how many the program has.
	ran, want map[string]int
	made      []*modelCall
	// lost are the calls of dead passes that ran, and whose result did not arrive yet.
	lost []*modelCall
	log  []string

	// The pass that lives now: how many more things it does before it dies, the steps
	// that denied it, the steps it got an outcome of, and the executors of dead passes
	// that attached again while it lives.
	pass        *agent
	life        int
	denied, got map[int64]bool
	back        map[string]func()
}

func (m *model) logf(format string, args ...any) { m.log = append(m.log, fmt.Sprintf(format, args...)) }

func (m *model) require(ok bool, rule string, args ...any) {
	if !ok {
		m.t.Helper()
		m.t.Fatalf("%s\nprogram %+v\n%s", fmt.Sprintf(rule, args...), m.program, strings.Join(m.log, "\n"))
	}
}

func (m *model) chance(oneIn int) bool { return m.random.IntN(oneIn) == 0 }

// TestRandomProgramsRunEachWriteOnce checks the promise of the call protocol from the side
// of the upstream (#455): however the passes of a program die, and whatever arrives late or
// twice, no write runs more often than the program makes it. A pass that finds nothing in
// doubt also finishes the program, so nothing that should run is missing.
func TestRandomProgramsRunEachWriteOnce(t *testing.T) {
	t.Parallel()
	const seeds = 60
	for _, mode := range []modelMode{
		{name: "results are lost", retries: 2, restart: true},
		{name: "late results", late: true, restart: true},
		{name: "late results and retries", retries: 3, late: true, restart: true},
		{name: "late results of executors that are back", retries: 3, late: true, back: true},
		{name: "old requests", retries: 1, resend: true, restart: true},
		{name: "everything", retries: 3, late: true, back: true, resend: true, restart: true},
		{name: "the server sees deaths late", retries: 2, late: true, slow: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			// The clock stands still until a call waits: then the dead passes go.
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				f.exec(t, "PRAGMA synchronous = OFF") // the model has no power cuts
				for seed := range uint64(seeds) {
					run, err := calls.CreateRun(context.Background(), f.engine, f.newRun(), nil)
					require.NoError(t, err)
					f.run = run
					m := &model{t: t, f: f, mode: mode, random: rand.New(rand.NewPCG(seed, 455)), ran: map[string]int{}, want: map[string]int{}}
					m.logf("seed %d", seed)
					m.write()
					for pass, passes := 1, 2+m.random.IntN(5); pass <= passes; pass++ {
						m.live(fmt.Sprintf("%d-%d", seed, pass), pass, pass == passes)
					}
					require.Len(t, f.spans(t), len(f.detail(t).Steps))
				}
			})
		})
	}
}

// write makes the program.
func (m *model) write() {
	m.volatile = m.chance(2)
	for i := range 1 + m.random.IntN(6) {
		key := m.random.IntN(2)
		item := modelItem{id: fmt.Sprintf("write %d", key), args: fmt.Sprintf(`{"key":%d}`, key)}
		switch m.random.IntN(5) {
		case 0:
			item.id, item.read = fmt.Sprintf("read %d", key), true
		case 1, 2:
			// All SDK steps have one name, so only their numbers and arguments differ.
			item = modelItem{id: fmt.Sprintf("item %d", i), args: fmt.Sprintf(`{"item":%d}`, i), step: "charge"}
		}
		m.program = append(m.program, item)
		m.want[item.id]++
	}
}

// live runs one pass. The last one does not die.
func (m *model) live(id string, number int, last bool) {
	m.pass, m.denied, m.got, m.back = m.f.attach(m.t, id), map[int64]bool{}, map[int64]bool{}, map[string]func(){}
	m.life = m.random.IntN(4*len(m.program) + 1)
	if last {
		m.life = 1 << 30
	}
	m.logf("pass %d", number)
	inDoubt := slices.ContainsFunc(m.f.detail(m.t).Steps, func(st journal.Step) bool {
		// After a restart, a write of a dead pass still runs until the start grace ends.
		return st.Status == journal.StepStatusInDoubt || st.Status == journal.StepStatusRunning && st.Effect == journal.StepEffectWrite
	})
	m.runProgram(number)
	if last && !inDoubt {
		m.require(len(m.denied) == 0, "the last pass was denied, and nothing was in doubt")
		for id, want := range m.want {
			m.require(m.ran[id] >= want, "%s ran %d times, and the program makes it %d times", id, m.ran[id], want)
		}
	}
	restart := m.mode.restart && m.chance(3)
	if restart && m.chance(2) {
		m.f.engine.Close() // the server dies first, and marks nothing
	}
	if m.mode.slow {
		time.AfterFunc(time.Duration(m.random.IntN(100))*time.Millisecond, m.pass.die)
	} else {
		m.pass.die()
	}
	for _, die := range m.back {
		die()
	}
	if restart {
		m.logf("the server restarts")
		m.f.engine.Close()
		m.f.engine = supervisor.New(m.f.db, shortGrace)
		m.t.Cleanup(m.f.engine.Close)
	}
}

func (m *model) runProgram(pass int) {
	for _, item := range m.program {
		if item.step != "" && m.volatile {
			item.args = strings.TrimSuffix(item.args, "}") + fmt.Sprintf(`,"pass":%d}`, pass)
		}
		for range m.mode.retries + 1 {
			m.arrivals()
			action, alive := m.call(item)
			if !alive {
				m.logf("dies")
				return
			}
			if action != calls.ActionDeny {
				break
			}
		}
	}
}

// survives reports whether the pass does one more thing.
func (m *model) survives() bool {
	m.life--
	return m.life >= 0
}

// call does what a shim does with one call of the agent. The pass can die before and after
// each step of it.
func (m *model) call(item modelItem) (action calls.Action, alive bool) {
	c := &modelCall{item: item}
	switch {
	case item.step != "":
		c.Call = m.pass.stepCall(item.step, item.args)
	case item.read:
		c.Call = m.pass.readCall(item.args)
	default:
		c.Call = m.pass.mergeCall(item.args)
	}
	if !m.survives() {
		return "", false
	}
	answer := m.f.begin(m.t, c.Call)
	c.seq, c.action = answer.Step.Seq, answer.Action
	m.made = append(m.made, c)
	m.logf("%s %s, occurrence %d: %s step %d %s", c.ClientCallID, item.id, c.Occurrence, c.action, c.seq, answer.Reason)
	if m.chance(3) {
		again := m.f.begin(m.t, c.Call)
		m.require(again.Action == c.action && again.Step.Seq == c.seq, "the begin, sent again: %s step %d", again.Action, again.Step.Seq)
	}
	switch c.action {
	case calls.ActionExecute:
		if !m.survives() {
			return "", false // the call never went upstream, which nobody knows
		}
		m.ran[item.id]++
		m.logf("%s goes upstream, run %d", item.id, m.ran[item.id])
		m.require(item.read || m.ran[item.id] <= m.want[item.id], "%s ran too often", item.id)
		c.value = fmt.Sprintf("%q", fmt.Sprintf("%s, run %d", item.id, m.ran[item.id]))
		if !m.survives() {
			m.lost = append(m.lost, c)
			return "", false
		}
		m.f.complete(m.t, &answer, c.ClientCallID, c.value)
		m.receive(c, c.value)
	case calls.ActionReplay:
		m.receive(c, string(answer.Value))
	case calls.ActionDeny:
		m.denied[c.seq] = true
	case calls.ActionWait:
		m.require(false, "no call waits")
	}
	return c.action, true
}

// receive checks a result that the pass gets.
func (m *model) receive(c *modelCall, value string) {
	m.require(strings.HasPrefix(value, fmt.Sprintf(`"%s,`, c.item.id)), "%s got the result %s", c.item.id, value)
	m.require(!m.got[c.seq], "the pass got step %d twice", c.seq)
	m.got[c.seq] = true
}

// arrivals delivers what dead passes and the network still had.
func (m *model) arrivals() {
	if m.mode.late && len(m.lost) > 0 && m.chance(2) {
		i := m.random.IntN(len(m.lost))
		if c := m.lost[i]; m.deliver(c) {
			m.lost = slices.Delete(m.lost, i, i+1)
		}
	}
	if m.mode.resend && len(m.made) > 0 && m.chance(3) {
		m.resend(m.made[m.random.IntN(len(m.made))])
	}
}

// deliver completes a call of a dead pass. With back, its executor can attach again first,
// and then stays as long as this pass. It then holds its steps as a live one, so it comes
// back only when it has nothing but the call in doubt, and it reports the result only after
// this pass was denied for it: otherwise two agents would be at work, whose calls all run.
func (m *model) deliver(c *modelCall) bool {
	if m.mode.back && m.back[c.ExecutorID] == nil && m.chance(2) && !slices.ContainsFunc(m.f.detail(m.t).Steps, func(st journal.Step) bool {
		return *st.ExecutorID == c.ExecutorID && (st.Seq != c.seq || st.Status != journal.StepStatusInDoubt)
	}) {
		m.logf("%s attaches again", c.ExecutorID)
		m.back[c.ExecutorID] = m.f.attach(m.t, c.ExecutorID).die
	}
	if m.back[c.ExecutorID] != nil && !m.denied[c.seq] {
		return false
	}
	m.complete(c)
	return true
}

func (m *model) complete(c *modelCall) {
	step, err := calls.Complete(context.Background(), m.f.engine, m.f.project, m.f.run.ID, c.seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Result: json.RawMessage(c.value)})
	m.logf("result of %s for step %d: %s %v", c.ClientCallID, c.seq, step.Status, err)
	if c.item.read {
		// A read runs again in the next pass, which then has the step.
		m.require(err == nil || errors.Is(err, calls.ErrNotHeld), "complete a read: %v", err)
		return
	}
	m.require(err == nil && step.Status == journal.StepStatusCompleted && string(step.Output.Value) == c.value,
		"the result %s of %s: %s %v", c.value, c.ClientCallID, step.Status, err)
}

// resend delivers the requests of a call again. The executor of a dead pass attaches for it.
func (m *model) resend(c *modelCall) {
	if c.value != "" && !slices.Contains(m.lost, c) {
		m.complete(c)
	}
	before := m.f.detail(m.t).Steps[c.seq-1].Status
	if c.ExecutorID != m.pass.id && m.back[c.ExecutorID] == nil {
		defer m.f.attach(m.t, c.ExecutorID).die()
	}
	answer := m.f.begin(m.t, c.Call)
	m.logf("%s again: %s step %d", c.ClientCallID, answer.Action, answer.Step.Seq)
	m.require(answer.Step.Seq == c.seq, "%s is now for step %d, and was for step %d", c.ClientCallID, answer.Step.Seq, c.seq)
	// After a restart of the server, the executor can be back before the start grace ends.
	// Its call then still runs, and gets the same answer.
	m.require(answer.Action != calls.ActionExecute || before == journal.StepStatusRunning, "%s was %s and runs again", c.ClientCallID, before)
	m.require(c.action != calls.ActionDeny || answer.Action == calls.ActionDeny, "%s was denied, and is now %s", c.ClientCallID, answer.Action)
}
