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

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
	"github.com/aryanvijaywargia/continua/internal/engine/supervisor"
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
	// decide lets a user decide the gates of writes in doubt, and the program wait for that. A
	// call that does not wait until the decision, or loses the answer of its claim, is made
	// again.
	decide bool
	// policy asks for an approval of each write, and denies those with the second key. A user
	// approves a call, rejects it, or lets its time pass, also after the call broke off. Its caller
	// can end the hold, and the next equal call takes the gate over (#589).
	policy bool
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
	// again is true when the call runs a step that may have run before.
	again bool
	// claimed is true when it claimed a decision, also when the pass did not get the answer.
	claimed bool
	// abandoned and unknown are true after the pass reported that, and withdrawn after it stopped
	// to wait for a decision.
	abandoned, unknown, withdrawn bool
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
	// skipped is true after an agent went on without the outcome of a call that it was denied.
	// Then the numbers of the calls after it are not those of the next pass. Another call with
	// equal arguments can have got the outcome, so the arguments do not tell either.
	skipped bool
	// ran counts the calls that went upstream, and want is how many the program has. The
	// agent beside it adds its own.
	ran, want map[string]int
	// approved has the approvals of a user with which no write ran, and holders the last call that
	// waited on each gate.
	approved map[uuid.UUID]bool
	holders  map[uuid.UUID]*modelCall
	// adopted counts the gates that another call took over.
	adopted int
	// upstream has the result of each step that ran, by seq. A user who decides looks it up.
	upstream map[int64]string
	made     []*modelCall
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
	// met are the arguments of the first call of it that met each step in doubt.
	met map[int64]string
	// read is the last run of each read that it made itself.
	read map[string]int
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
		agent: m.f.attach(m.t, id), life: life, denied: map[int64]bool{}, got: map[int64]bool{}, had: map[int64]bool{}, met: map[int64]string{},
		read: map[string]int{}, told: map[string]int{}, wanted: map[string]int{}, done: map[string]int{},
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
// caller was told. A write that needs an approval runs once for each one (#595), and one that the
// policy denies never. A pass that finds nothing in doubt is not denied. After a pass ran a read, it
// gets no older result of that read (#710).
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
		{name: "a user decides", retries: 2, restart: true, unknown: true, once: true, decide: true},
		{name: "a user decides, and everything", retries: 3, late: true, back: true, resend: true, restart: true, abandon: true, unknown: true, once: true, decide: true},
		{name: "a policy", retries: 2, restart: true, policy: true},
		{name: "a policy, and everything", retries: 3, late: true, back: true, resend: true, restart: true, abandon: true, unknown: true, policy: true},
		{name: "a policy, and a user decides on everything", retries: 3, late: true, back: true, resend: true, restart: true, abandon: true, unknown: true, once: true, decide: true, policy: true},
		{name: "a policy, and two agents", retries: 2, late: true, restart: true, beside: true, policy: true},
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
				adopted := 0
				f := newFixture(t, shortGrace)
				f.exec(t, "PRAGMA synchronous = OFF") // the model has no power cuts
				if mode.policy {
					f.usePolicy(t, modelPolicy)
				}
				for seed := range seeds {
					run, err := calls.CreateRun(context.Background(), f.engine, f.newRun(), nil)
					require.NoError(t, err)
					f.run = run
					m := &model{t: t, f: f, mode: mode, random: rand.New(rand.NewPCG(seed, 455)), ran: map[string]int{}, want: map[string]int{}, approved: map[uuid.UUID]bool{}, holders: map[uuid.UUID]*modelCall{}, upstream: map[int64]string{}}
					m.logf("seed %d", seed)
					m.write()
					for pass, passes := 1, 2+m.random.IntN(5); pass <= passes; pass++ {
						m.live(fmt.Sprintf("%d-%d", seed, pass), pass, pass == passes)
					}
					require.Equal(t, spansOf(f.detail(t)), len(f.spans(t)), "seed %d", seed)
					adopted += m.adopted
					if mode.policy {
						time.Sleep(11 * time.Second) // an equal write of the next run would take an open gate over
					}
				}
				require.Equal(t, mode.policy, adopted > 0)
			})
		})
	}
}

// spansOf returns how many spans the run has: one for each step, and one for each gate under each step
// that held it.
func spansOf(detail journal.RunDetail) int {
	holder := map[uuid.UUID]int64{}
	for i := range detail.Gates {
		holder[detail.Gates[i].ID] = detail.Gates[i].Seq
	}
	n := len(detail.Steps) + len(detail.Gates)
	for i := range detail.Steps {
		if st := &detail.Steps[i]; st.GateID != nil && holder[*st.GateID] != st.Seq {
			n++
		}
	}
	return n
}

// modelPolicy is the policy of the mode policy. It leaves the reads alone.
const modelPolicy = `{"servers": {
	"github": {"tools": [
		{"match": "merge", "verdict": "deny", "when": {"path": "$.key", "op": "==", "value": 1}},
		{"match": "merge", "verdict": "require_approval", "gate_timeout": "10s"}]},
	"sdk": {"tools": [{"match": "charge", "verdict": "require_approval", "gate_timeout": "10s"}]}}}`

// write makes the program.
func (m *model) write() {
	// When the order or the agent changes too, only equal arguments tell the steps apart.
	// The same after a call that waited for an approval and broke off, which counts for its pass.
	m.volatile = m.chance(2) && !m.mode.shuffle && !m.mode.beside && !m.mode.policy
	keys, items := 2, 4
	if m.mode.decide {
		keys, items = 1, 2 // equal calls after a decision are what can go wrong
	}
	for i := range 1 + m.random.IntN(6) {
		key := m.random.IntN(keys)
		item := modelItem{id: fmt.Sprintf("write %d", key), args: fmt.Sprintf(`{"key":%d}`, key)}
		switch m.random.IntN(5) {
		case 0:
			item.id, item.read = fmt.Sprintf("read %d", key), true
		case 1, 2:
			// All SDK steps have one name, and some have equal arguments too. Not when the
			// arguments change from pass to pass: then only the numbers tell the steps apart, and
			// a pass that skips one of two equal steps moves the numbers of the others.
			n := m.random.IntN(items)
			if m.volatile {
				n = i
			}
			item = modelItem{id: fmt.Sprintf("item %d", n), args: fmt.Sprintf(`{"item":%d}`, n), step: "charge"}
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
		m.require(inDoubt || m.mode.policy || m.pass.unsure || m.mode.shuffle || m.mode.beside || len(m.pass.denied) == 0, "the last pass was denied, and nothing was in doubt")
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
		var action calls.Action
		if item.step != "" && m.volatile {
			item.args = strings.TrimSuffix(item.args, "}") + fmt.Sprintf(`,"pass":%d}`, pass)
		}
		for range m.mode.retries + 1 {
			m.arrivals()
			var alive bool
			if action, alive = m.call(item); !alive {
				m.logf("dies")
				return
			}
			if !told(action) {
				break
			}
		}
		m.skipped = m.skipped || told(action)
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
	m.made = append(m.made, c)
	m.logf("%s %s, occurrence %d: %s step %d %s", c.ClientCallID, item.id, c.Occurrence, c.action, c.seq, answer.Reason)
	if m.chance(3) {
		again := m.f.begin(m.t, c.Call)
		m.require(again.Action == c.action && again.Step.Seq == c.seq, "the begin, sent again: %s step %d", again.Action, again.Step.Seq)
	}
	if m.mode.decide && c.action == calls.ActionWait && answer.Gate.Kind == journal.GateKindInDoubt {
		if alive = m.awaitDecision(c, &answer); !alive {
			return "", false
		}
	}
	if c.action == calls.ActionWait && answer.Gate.Kind == journal.GateKindApproval {
		if alive = m.awaitApproval(c, &answer); !alive {
			return "", false
		}
	}
	if m.mode.once && item.step != "" {
		// A call that still waits did not get its step.
		if waits := m.mode.decide && c.action == calls.ActionWait; waits || m.pass.had[c.seq] {
			m.pass.occurrence[item.step]--
		} else {
			m.pass.had[c.seq] = true
		}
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
		if c.again {
			m.require(m.upstream[c.seq] == "", "step %d ran before, with the result %s", c.seq, m.upstream[c.seq])
			// The step runs with the arguments that it had, also when the call has others.
			if ran := m.itemWith(answer.Value); ran.id != item.id {
				m.require(m.skipped, "%s runs again with %s", item.id, answer.Value)
				m.pass.told[item.id]++
				item, c.item = ran, ran
			}
		}
		if m.mode.policy && !item.read && !c.again { // a decision on a write in doubt is an approval too
			gate := m.f.detail(m.t).Steps[c.seq-1].GateID
			m.require(gate != nil && m.approved[*gate], "%s runs as step %d without an approval", item.id, c.seq)
			m.require(item.id != "write 1", "the policy denies %s, and it runs", item.id)
			delete(m.approved, *gate)
		}
		m.ran[item.id]++
		m.logf("%s goes upstream, run %d", item.id, m.ran[item.id])
		m.require(item.read || m.ran[item.id] <= m.want[item.id], "%s ran too often", item.id)
		c.value = fmt.Sprintf("%q", fmt.Sprintf("%s, run %d", item.id, m.ran[item.id]))
		if !item.read {
			m.upstream[c.seq] = c.value
		}
		if answer.Step.Attempt == 1 { // not a read of a dead pass
			m.pass.count([]string{item.id, item.step}, true, false)
		} else if c.again {
			m.pass.count([]string{item.id, item.step}, false, true)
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
		m.require(c.action == calls.ActionDeny || m.mode.policy || answer.Gate != nil && answer.Gate.Kind == journal.GateKindInDoubt, "%s waits on a gate %+v", item.id, answer.Gate)
		m.pass.denied[c.seq] = true
		m.pass.told[item.id]++
		m.pass.count([]string{item.id, item.step}, false, true)
	}
	return c.action, true
}

// awaitDecision does what the Python SDK does with a call that waits on the gate of a write in
// doubt. The user can take no decision yet, and otherwise looks up whether the write ran. The
// call can break off before its claim, or while the answer of the claim is on its way: then the
// SDK asks for that answer with the begin, and gives back what the claim got. In both cases
// the call still waits as far as the agent knows. alive is false when the pass died.
func (m *model) awaitDecision(c *modelCall, answer *calls.Answer) (alive bool) {
	first, met := m.pass.met[c.seq]
	if !met {
		m.pass.met[c.seq] = c.item.args
	}
	if own := m.itemWith(m.f.gateOf(m.t, answer).Input.Value).id == c.item.id; met && first != c.item.args && !own || m.chance(4) {
		return true // it is not the call of the gate, or nobody decides
	}
	if answer.Gate.Status == journal.GateStatusPending {
		decision := gates.Decision{Verdict: journal.GateVerdictApprove}
		if value := m.upstream[c.seq]; value != "" {
			decision = gates.Decision{Verdict: journal.GateVerdictSupplyResult, Result: json.RawMessage(value)}
		} else if m.chance(6) {
			decision.Verdict = journal.GateVerdictReject
		}
		m.f.decide(m.t, answer, decision)
		m.logf("the user decides on step %d: %s", c.seq, decision.Verdict)
	}
	if !m.survives() {
		return false
	}
	if m.chance(4) {
		return true // the call breaks off before its claim
	}
	claimed := m.f.claim(m.t, answer, c.Call)
	m.logf("%s claims step %d: %s %s", c.ClientCallID, c.seq, claimed.Action, claimed.Reason)
	c.again, c.claimed = claimed.Action == calls.ActionExecute, claimed.Action != calls.ActionDeny
	if !m.survives() {
		if c.again && m.mode.late {
			m.lost = append(m.lost, c)
		}
		return false
	}
	if claimed.Action == calls.ActionDeny || !m.chance(3) {
		*answer, c.action = claimed, claimed.Action
		return true
	}
	again := m.f.begin(m.t, c.Call)
	m.require(again.Action == claimed.Action && again.Step.Seq == c.seq, "the begin after a lost claim: %s step %d", again.Action, again.Step.Seq)
	if c.again {
		m.abandon(c)
		return true
	}
	text, undelivered := "the program did not get the answer", true
	_, err := calls.Complete(context.Background(), m.f.engine, m.f.project, m.f.run.ID, c.seq,
		&calls.Completion{ClientCallID: c.ClientCallID, Error: &text, OutcomeUnknown: true, Undelivered: &undelivered})
	m.logf("%s gives the result of step %d back: %v", c.ClientCallID, c.seq, err)
	m.require(err == nil, "give back step %d: %v", c.seq, err)
	return true
}

// awaitApproval lets a user decide on the approval gate of the call, or not, and the call claim
// the decision, or not. The gate can be one that an earlier call left, with a decision. alive is
// false when the pass died.
func (m *model) awaitApproval(c *modelCall, answer *calls.Answer) (alive bool) {
	gate, want := answer.Gate, calls.ActionExecute
	if before := m.holders[gate.ID]; before != nil {
		m.adopted++
		m.require(!m.waits(before), "%s took the gate of %s, which still waits", c.ClientCallID, before.ClientCallID)
	} else {
		for _, g := range m.f.detail(m.t).Gates {
			// A claim used an approval up, also when nobody knows whether its call ran.
			if left := m.holders[g.ID]; g.Status == journal.GateStatusApproved && g.Kind == journal.GateKindApproval && left != nil {
				m.require(left.item != c.item || m.waits(left) || !time.Now().Before(g.ExpiresAt), "%s asks again, and nobody used the approval of %s", c.ClientCallID, left.ClientCallID)
			}
		}
	}
	m.holders[gate.ID] = c
	switch event := m.random.IntN(6); {
	case gate.Status == journal.GateStatusRejected:
		want = calls.ActionDeny
	case gate.Status == journal.GateStatusApproved:
	case event == 0:
		m.decideApproval(gate, journal.GateVerdictReject)
		want = calls.ActionDeny
	case event == 1:
		time.Sleep(11 * time.Second)
		want = calls.ActionDeny
	case event == 2:
		want = calls.ActionWait
	default:
		m.decideApproval(gate, journal.GateVerdictApprove)
	}
	if !m.survives() {
		return false
	}
	switch m.random.IntN(6) {
	case 0:
		return true // the call breaks off before its claim
	case 1:
		m.endHold(c)
		return true
	}
	claimed := m.f.claim(m.t, answer, c.Call)
	m.logf("%s claims step %d: %s %s", c.ClientCallID, c.seq, claimed.Action, claimed.Reason)
	m.require(claimed.Action == want, "the claim of step %d: %s, and not %s", c.seq, claimed.Action, want)
	if want == calls.ActionWait {
		if m.chance(2) {
			m.endHold(c)
		}
		return true
	}
	c.claimed = want == calls.ActionExecute
	*answer, c.action = claimed, claimed.Action
	return m.survives()
}

// waits reports whether the call can still claim the decision on its gate.
func (m *model) waits(c *modelCall) bool {
	lives := c.ExecutorID == m.pass.id || m.beside != nil && c.ExecutorID == m.beside.id || m.back[c.ExecutorID] != nil
	return lives && !c.withdrawn && !c.abandoned
}

func (m *model) decideApproval(gate *journal.Gate, verdict journal.GateVerdict) {
	decideGate(m.t, m.f, m.f.project, gate.ID, gates.Decision{Verdict: verdict})
	m.approved[gate.ID] = verdict == journal.GateVerdictApprove
	m.logf("the user decides on gate %s of step %d: %s", gate.ID, gate.Seq, verdict)
}

// decideLater lets the user decide on a gate whose call may be gone.
func (m *model) decideLater() {
	open := m.f.detail(m.t).Gates
	open = slices.DeleteFunc(open, func(g journal.Gate) bool {
		return g.Kind != journal.GateKindApproval || g.Status != journal.GateStatusPending
	})
	if len(open) == 0 {
		return
	}
	verdict := journal.GateVerdictApprove
	if m.chance(4) {
		verdict = journal.GateVerdictReject
	}
	m.decideApproval(&open[m.random.IntN(len(open))], verdict)
}

// endHold gives up the wait of a call at the end of its hold, as a shim does. The call does not
// count. An SDK program abandons it.
func (m *model) endHold(c *modelCall) {
	if c.item.step != "" {
		m.abandon(c)
		if !m.mode.once { // else call does it, as for each call that waits
			m.pass.occurrence[c.item.step]--
		}
		return
	}
	require.NoError(m.t, calls.Withdraw(context.Background(), m.f.engine, m.f.project, c.ExecutorID, c.ClientCallID))
	m.logf("%s ends its hold, step %d", c.ClientCallID, c.seq)
	c.withdrawn = true
	m.pass.occurrence[c.item.args]--
}

// itemWith returns the item of the program with these arguments, which can also have the number
// of a pass.
func (m *model) itemWith(args json.RawMessage) modelItem {
	i := slices.IndexFunc(m.program, func(item modelItem) bool {
		return !item.read && strings.HasPrefix(string(args), strings.TrimSuffix(item.args, "}"))
	})
	m.require(i >= 0, "no item has the arguments %s", args)
	return m.program[i]
}

// giveUp abandons a call that did not go upstream, and makes it again. A caller that lost the
// answer of the begin asks for it in the background, so the new call can begin first. The SDK asks
// for it before the new call.
func (m *model) giveUp(c *modelCall) (action calls.Action, alive bool) {
	if c.item.step != "" || m.mode.decide || m.chance(2) {
		m.abandon(c)
		delete(m.pass.had, c.seq)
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
	step, err := calls.Abandon(context.Background(), m.f.engine, m.f.project, m.f.run.ID, c.seq, c.ClientCallID, nil)
	m.logf("%s did not go upstream, step %d: %s %v", c.ClientCallID, c.seq, step.Status, err)
	if c.item.read && errors.Is(err, calls.ErrNotHeld) {
		return // the next pass has the step
	}
	if m.mode.decide && errors.Is(err, calls.ErrNotHeld) {
		c.abandoned = true
		return // another call claimed the decision on the step
	}
	want := journal.StepStatusAbandoned
	if c.again {
		want = journal.StepStatusInDoubt // an earlier attempt may have run
	}
	m.require(err == nil && step.Status == want, "abandon %s: %s %v", c.ClientCallID, step.Status, err)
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
		// A claim does not say with which arguments the call began. The gate shows those of the step.
		diverged := c.claimed || m.f.detail(m.t).Steps[c.seq-1].Diverged
		m.require(diverged && (m.mode.shuffle || m.mode.beside || m.skipped), "%s got the result %s", c.item.id, value)
		m.pass.told[c.item.id]++
	}
	if c.item.read {
		var run int
		_, err := fmt.Sscanf(value, fmt.Sprintf(`"%s, run %%d"`, c.item.id), &run)
		m.require(err == nil && run >= m.pass.read[c.item.id], "%s got the result %s after its own run %d", c.item.id, value, m.pass.read[c.item.id])
		if c.action == calls.ActionExecute {
			m.pass.read[c.item.id] = run
		}
	}
	m.require(!m.pass.got[c.seq], "the pass got step %d twice", c.seq)
	m.pass.got[c.seq] = true
}

// workBeside lets the other agent make some calls of the program, each of which it wants.
// It dies as the program does, and another one comes.
func (m *model) workBeside() {
	if m.beside == nil {
		m.beside = m.attach(fmt.Sprintf("beside-%s-%d", m.f.run.ID, len(m.log)), m.random.IntN(16))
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
	if m.mode.policy && m.chance(3) {
		m.decideLater()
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
	if c.withdrawn {
		_, err := calls.Begin(context.Background(), m.f.engine, m.f.project, m.f.run.ID, c.Call)
		require.ErrorIs(m.t, err, calls.ErrWithdrawn)
		return
	}
	answer := m.f.begin(m.t, c.Call)
	m.logf("%s again: %s step %d", c.ClientCallID, answer.Action, answer.Step.Seq)
	m.require(answer.Step.Seq == c.seq, "%s is now for step %d, and was for step %d", c.ClientCallID, answer.Step.Seq, c.seq)
	// After a restart of the server, the executor can be back before the start grace ends.
	// Its call then still runs, and gets the same answer.
	m.require(answer.Action != calls.ActionExecute || before == journal.StepStatusRunning, "%s was %s and runs again", c.ClientCallID, before)
	m.require(!told(c.action) || c.claimed || told(answer.Action), "%s was denied, and is now %s", c.ClientCallID, answer.Action)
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
