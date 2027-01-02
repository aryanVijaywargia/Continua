package calls_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/aryanvijaywargia/continua/internal/engine/calls"
	"github.com/aryanvijaywargia/continua/internal/engine/gates"
	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// The recorded result of a write is damaged on disk. No equal call of the next pass gets it, and
// none runs the write again: the failed begin must not use the result up.
func TestADamagedResultOfAWrite(t *testing.T) {
	t.Parallel()
	for name, call := range map[string]func(*agent) *calls.Call{
		"mcp":  func(a *agent) *calls.Call { return a.mergeCall(`{"pr":1}`) },
		"step": func(a *agent) *calls.Call { return a.stepCall("merge", `{"pr":1}`) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, shortGrace)
			one := f.attach(t, "one")
			c := call(one)
			answer := f.begin(t, c)
			require.Equal(t, calls.ActionExecute, answer.Action)
			f.complete(t, &answer, c.ClientCallID, `"`+strings.Repeat("x", journal.InlineLimit)+`"`)
			one.die()
			f.exec(t, `UPDATE engine_payloads SET body = CAST(replace(body, 'xx', 'xy') AS BLOB)`)

			two := f.attach(t, "two")
			for range 2 {
				// A shim counts the calls that it got an answer for, so the number stays 1.
				two.occurrence = map[string]int64{}
				_, err := calls.Begin(context.Background(), f.engine, f.project, f.run.ID, call(two))
				require.ErrorIs(t, err, journal.ErrPayloadDamaged)
			}
			assert.Len(t, f.detail(t).Steps, 1)
		})
	}
}

// The edited arguments of an approval are damaged on disk: the claim fails, and the write does
// not count as one that may have run.
func TestDamagedArgumentsOfAnApproval(t *testing.T) {
	t.Parallel()
	f := newFixture(t, shortGrace)
	f.record(t, f.attach(t, "recorder").mergeCall(`{"pr": 1}`), `{"merged": 1}`)
	f.replay(t, 0)
	c := f.attach(t, "agent").mergeCall(`{"pr": 9}`)
	answer := f.begin(t, c)
	f.decide(t, &answer, gates.Decision{
		Verdict: journal.GateVerdictApprove, EditedArgs: json.RawMessage(`{"pr": "` + strings.Repeat("x", journal.InlineLimit) + `"}`),
	})
	f.exec(t, `UPDATE engine_payloads SET body = CAST(replace(body, 'xx', 'xy') AS BLOB)`)
	for range 2 {
		_, err := calls.Claim(context.Background(), f.engine, f.project, f.run.ID, answer.Step.Seq,
			calls.Claimant{ClientCallID: c.ClientCallID, ExecutorID: c.ExecutorID}, 0)
		require.ErrorIs(t, err, journal.ErrPayloadDamaged)
	}
	assert.Equal(t, journal.GateStatusApproved, f.gateOf(t, &answer).Status)
}
