package calls_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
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
	// shuffle puts the program into another order in each pass.
	shuffle bool
	// beside lets another agent work in the run at the same time, with the same calls.
	beside bool
	// abandon lets a pass give calls up that it was told to execute, and unknown lets it lose
	// the answer of the upstream while it lives. Its agent then makes the call again.
	abandon, unknown bool
	// once lets a pass count each SDK step once, as the Python SDK does: a call that gets a
	// step which the pass had before does not count.
	once bool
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
	// abandoned and unknown are true after the pass reported that.
	abandoned, unknown bool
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
	// ran counts the calls that went upstream, and want is how many the program has. The
	// agent beside it adds its own.
	ran, want map[string]int
	made      []*modelCall
	// lost are the calls whose result did not arrive yet: they ran, and their pass died or
	// lost the answer. One without a result did not go upstream, which did not arrive either.
	lost []*modelCall
	log  []string

	// The pass that is at work, the one of the agent beside it, which can be nil, and the
	// executors of dead passes that attached again while the pass lives.
	pass, beside *modelPass
	back         map[string]func()
}

// modelPass is a pass that lives.
type modelPass struct {
	*agent
	life int // how many more things it does before it dies
	// denied are the steps that denied it or whose answer it lost, and got those whose
	// outcome it got.
	denied, got map[int64]bool
	// had are the steps that a call of it had.
	had map[int64]bool
	// unsure is true after it lost an answer.
	unsure bool
	// told counts the calls whose caller knows that they did not run: they were denied, or
	// got the outcome of a step with other arguments.
	told map[string]int
	// wanted counts the calls since the pass first ran one like it, with that one, and
	// done how many of them ran or were denied. A step counts under its name too.
	wanted, done map[string]int
}

func (m *model) attach(id string, life int) *modelPass {
	return &modelPass{
		agent: m.f.attach(m.t, id), life: life, denied: map[int64]bool{}, got: map[int64]bool{}, had: map[int64]bool{},
		told: map[string]int{}, wanted: map[string]int{}, done: map[string]int{},
	}
}

// count counts a call of the pass that ran, was denied, or got a recorded outcome. After a
// pass ran a call, each further one that it wants must run or be denied: none is dropped.
func (p *modelPass) count(keys []string, ran, denied bool) (dropped bool) {
	for _, key := range keys {
		if key == "" || p.wanted[key] == 0 && !ran {
			continue
		}
		p.wanted[key]++
		if ran || denied {
			p.done[key]++
		}
		dropped = dropped || p.done[key] < p.wanted[key]
	}
	return dropped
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
// twice, no write runs more often than the program makes it, and none is missing unless its
// caller was told. A pass that finds nothing in doubt is not denied.
//
// Each mode runs 20 programs. CONTINUA_MODEL_SEEDS sets another number, for a long run after
// a change of the rules:
//
//	CONTINUA_MODEL_SEEDS=1000 go test ./internal/engine/calls -run TestRandomPrograms -timeout 30m
func TestRandomProgramsRunEachWriteOnce(t *testing.T) {
	t.Parallel()
	seeds := modelSeeds(t)
	for _, mode := range []modelMode{
		{name: "results are lost", retries: 2, restart: true},
		{name: "late results", late: true, restart: true},
		{name: "late results and retries", retries: 3, late: true, restart: true},
		{name: "late results of executors that are back", retries: 3, late: true, back: true},
		{name: "old requests", retries: 1, resend: true, restart: true},
		{name: "calls that do not go upstream", retries: 1, late: true, resend: true, restart: true, abandon: true},
		{name: "answers that the upstream loses", retries: 2, late: true, resend: true, restart: true, unknown: true},
		{name: "everything", retries: 3, late: true, back: true, resend: true, restart: true, abandon: true, unknown: true},
		{name: "everything, and each step counts once", retries: 3, late: true, back: true, resend: true, restart: true, abandon: true, unknown: true, once: true},
		{name: "lost answers, and each step counts once", retries: 3, late: true, restart: true, unknown: true, once: true},
		{name: "the server sees deaths late", retries: 2, late: true, slow: true, abandon: true, unknown: true},
		{name: "steps in another order", retries: 1, late: true, restart: true, shuffle: true},
		{name: "two agents", retries: 1, late: true, restart: true, beside: true},
		{name: "two agents, steps in another order", retries: 2, late: true, restart: true, shuffle: true, beside: true},
		{name: "two agents that lose answers", retries: 2, late: true, restart: true, beside: true, abandon: true, unknown: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			// The clock stands still until a call waits: then the dead passes go.
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, shortGrace)
				f.exec(t, "PRAGMA synchronous = OFF") // the model has no power cuts
				for seed := range seeds {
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
	// When the order or the agent changes too, only equal arguments tell the steps apart.
	m.volatile = m.chance(2) && !m.mode.shuffle && !m.mode.beside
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
	m.pass, m.back = m.attach(id, m.random.IntN(4*len(m.program)+1)), map[string]func(){}
	if last {
		m.pass.life = 1 << 30
	}
	m.logf("pass %d", number)
	if m.mode.shuffle {
		m.random.Shuffle(len(m.program), func(i, j int) { m.program[i], m.program[j] = m.program[j], m.program[i] })
	}
	inDoubt := slices.ContainsFunc(m.f.detail(m.t).Steps, func(st journal.Step) bool {
		// After a restart, a write of a dead pass still runs until the start grace ends.
		return st.Status == journal.StepStatusInDoubt || st.Status == journal.StepStatusRunning && st.Effect == journal.StepEffectWrite
	})
	m.runProgram(number)
	if last {
		m.require(inDoubt || m.pass.unsure || m.mode.shuffle || m.mode.beside || len(m.pass.denied) == 0, "the last pass was denied, and nothing was in doubt")
		for _, item := range m.program {
			want := 0
			for _, other := range m.program {
				if other.id == item.id {
					want++
				}
			}
			m.require(m.ran[item.id]+m.pass.told[item.id] >= want, "%s ran %d times, and the program makes it %d times", item.id, m.ran[item.id], want)
		}
	}
	restart := m.mode.restart && m.chance(3)
	if m.beside != nil && (restart || last) {
		m.beside.die()
		m.beside = nil
	}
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
			if !told(action) {
				break
			}
		}
	}
}

// survives reports whether the pass does one more thing.
func (m *model) survives() bool {
	m.pass.life--
	return m.pass.life >= 0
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
	if m.mode.once && item.step != "" && m.pass.had[c.seq] {
		m.pass.occurrence[item.step]--
	}
	m.pass.had[c.seq] = true
	m.made = append(m.made, c)
	m.logf("%s %s, occurrence %d: %s step %d %s", c.ClientCallID, item.id, c.Occurrence, c.action, c.seq, answer.Reason)
	if m.chance(3) {
		again := m.f.begin(m.t, c.Call)
		m.require(again.Action == c.action && again.Step.Seq == c.seq, "the begin, sent again: %s step %d", again.Action, again.Step.Seq)
	}
	switch c.action {
	case calls.ActionExecute:
		if !m.survives() {
			if m.mode.abandon && m.mode.late {
				m.lost = append(m.lost, c)
			}
			return "", false // the call never went upstream, which nobody knows
		}
		if m.mode.abandon && m.chance(3) {
			return m.giveUp(c)
		}
		m.ran[item.id]++
		m.logf("%s goes upstream, run %d", item.id, m.ran[item.id])
		m.require(item.read || m.ran[item.id] <= m.want[item.id], "%s ran too often", item.id)
		c.value = fmt.Sprintf("%q", fmt.Sprintf("%s, run %d", item.id, m.ran[item.id]))
		if answer.Step.Attempt == 1 { // not a read of a dead pass
			m.pass.count([]string{item.id, item.step}, true, false)
		}
		if !m.survives() {
			m.lost = append(m.lost, c)
			return "", false
		}
		if m.mode.unknown && !item.read && m.chance(3) {
			m.loseAnswer(c)
			return calls.ActionDeny, true
		}
		m.f.complete(m.t, &answer, c.ClientCallID, c.value)
		m.receive(c, c.value)
	case calls.ActionReplay:
		m.receive(c, string(answer.Value))
		keys := []string{item.id}
		if answer.Step.Diverged {
			keys = []string{item.step}
		}
		// The outcome of a call that was denied is for that call, which is counted.
		m.require(m.pass.denied[c.seq] || !m.pass.count(keys, false, false), "%s is dropped: it got the outcome of another pass", item.id)
	case calls.ActionDeny, calls.ActionWait:
		m.require(c.action == calls.ActionDeny || answer.Gate != nil && answer.Gate.Kind == journal.GateKindInDoubt, "%s waits on a gate %+v", item.id, answer.Gate)
		m.pass.denied[c.seq] = true
		m.pass.told[item.id]++
		m.pass.count([]string{item.id, item.step}, false, true)
	}
	return c.action, true
}

// giveUp abandons a call that did not go upstream, and makes it again. A caller that lost the
// answer of the begin asks for it in the background, so the new call can begin first.
func (m *model) giveUp(c *modelCall) (action calls.Action, alive bool) {
	if c.item.step != "" || m.chance(2) {
		m.abandon(c)
		// An abandoned call does not count.
		if c.item.step != "" {
			m.pass.occurrence[c.item.step]--
		} else {
			m.pass.occurrence[c.item.args]--
		}
		return m.call(c.item)
	}
	if action, alive = m.call(c.item); alive {
		m.abandon(c)
	} else if m.mode.late {
		m.lost = append(m.lost, c)
	}
	return action, alive
}

func (m *model) abandon(c *modelCall) {
	step, err := calls.Abandon(context.Background(), m.f.engine, m.f.project, m.f.run.ID, c.seq, c.ClientCallID)
	m.logf("%s did not go upstream, step %d: %s %v", c.ClientCallID, c.seq, step.Status, err)
	if c.item.read && errors.Is(err, calls.ErrNotHeld) {
		return // the next pass has the step
	}
	m.require(err == nil && step.Status == journal.StepStatusAbandoned, "abandon %s: %s %v", c.ClientCallID, step.Status, err)
	c.abandoned = true
}

// loseAnswer reports that the call went upstream and may have run. The pass is owed the
// result, which can still arrive.
func (m *model) loseAnswer(c *modelCall) {
	m.reportUnknown(c)
	m.pass.unsure, m.pass.denied[c.seq] = true, true
	c.unknown = true
	if m.mode.late {
		m.lost = append(m.lost, c)
	}
}

func (m *model) reportUnknown(c *modelCall) {
	text := "the answer is lost"
	step, err := calls.Complete(context.Background(), m.f.engine, m.f.project, m.f.run.ID, c.seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Error: &text, OutcomeUnknown: true})
	m.logf("%s lost the answer for step %d: %s %v", c.ClientCallID, c.seq, step.Status, err)
	m.require(err == nil, "report that the answer of %s is lost: %v", c.ClientCallID, err)
}

// receive checks a result that the pass gets.
func (m *model) receive(c *modelCall, value string) {
	if !strings.HasPrefix(value, fmt.Sprintf(`"%s,`, c.item.id)) {
		diverged := m.f.detail(m.t).Steps[c.seq-1].Diverged
		m.require(diverged && (m.mode.shuffle || m.mode.beside), "%s got the result %s", c.item.id, value)
		m.pass.told[c.item.id]++
	}
	m.require(!m.pass.got[c.seq], "the pass got step %d twice", c.seq)
	m.pass.got[c.seq] = true
}

// workBeside lets the other agent make some calls of the program, each of which it wants.
// It dies as the program does, and another one comes.
func (m *model) workBeside() {
	if m.beside == nil {
		m.beside = m.attach(fmt.Sprintf("beside-%d", len(m.log)), m.random.IntN(16))
	}
	m.pass, m.beside = m.beside, m.pass
	for range 1 + m.random.IntN(3) {
		item := m.program[m.random.IntN(len(m.program))]
		m.want[item.id]++
		if _, alive := m.call(item); !alive {
			m.logf("%s dies", m.pass.id)
			m.pass.die()
			m.pass = nil
			break
		}
	}
	m.pass, m.beside = m.beside, m.pass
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
	if m.mode.beside && m.chance(3) {
		m.workBeside()
	}
}

// deliver reports what became of a lost call. With back, the executor of a dead pass can
// attach again first, and then stays as long as this pass. It then holds its steps as a live
// one, so it comes back only when it has nothing but the call in doubt, and it reports the
// result only after this pass was denied for it: otherwise two agents would be at work,
// whose calls all run.
func (m *model) deliver(c *modelCall) bool {
	if m.mode.back && c.ExecutorID != m.pass.id && m.back[c.ExecutorID] == nil && m.chance(2) && !slices.ContainsFunc(m.f.detail(m.t).Steps, func(st journal.Step) bool {
		return *st.ExecutorID == c.ExecutorID && (st.Seq != c.seq || st.Status != journal.StepStatusInDoubt)
	}) {
		m.logf("%s attaches again", c.ExecutorID)
		m.back[c.ExecutorID] = m.f.attach(m.t, c.ExecutorID).die
	}
	if m.back[c.ExecutorID] != nil && !m.pass.denied[c.seq] {
		return false
	}
	if c.value == "" {
		m.abandon(c)
	} else {
		m.complete(c)
	}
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
	switch lost := slices.Contains(m.lost, c); {
	case c.abandoned:
		m.abandon(c)
	case c.unknown && (lost || m.chance(2)):
		m.reportUnknown(c)
	case c.value != "" && !lost:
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
	m.require(!told(c.action) || told(answer.Action), "%s was denied, and is now %s", c.ClientCallID, answer.Action)
}

// told reports whether the agent hears that its call did not run: it was denied, or waits on
// an in_doubt gate, which the shim refuses (#591).
func told(action calls.Action) bool {
	return action == calls.ActionDeny || action == calls.ActionWait
}

// modelSeeds returns the number of seeds of a random test: 20, or CONTINUA_MODEL_SEEDS.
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
