package shim

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
)

// gated makes the fake answer each begin with a wait on a gate of this kind, for holdFor. claim
// answers the claims: n counts them from 1. Without it each claim waits and has no decision.
func (f *fakeContinua) gated(kind contract.GateKind, holdFor time.Duration, claim func(n int, w http.ResponseWriter)) {
	gate := uuid.New()
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		switch op {
		case "begin":
			_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":%d,"action":"wait","hold_for_ms":%d,"gate":{"id":%q,"kind":%q,"run_id":%q,"origin_run_id":%q}}`,
				f.run, n, holdFor.Milliseconds(), gate, kind, f.run, f.run)
		case "claim":
			if claim != nil {
				claim(n, w)
				return true
			}
			var sent contract.CallClaimRequest
			claims := f.sent("claim")
			_ = json.Unmarshal(claims[len(claims)-1].body, &sent)
			time.Sleep(time.Duration(*sent.WaitMs) * time.Millisecond)
			w.WriteHeader(http.StatusNoContent)
		default:
			return false
		}
		return true
	}
}

func (f *fakeContinua) execute(w io.Writer, args string) {
	_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":1,"action":"execute","effective_args":%s}`, f.run, args)
}

// The shim holds the call until the decision, and sends it with the arguments of the decision: the
// bytes that came when they are the same. A claim without an answer goes again.
func TestACallWaitsForTheDecision(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, args, want string }{
		{"the same arguments", `{ "n":1 }`, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"write","arguments":{"n":1}}}`},
		{
			"edited arguments", `{"n":12345678901234567890}`,
			`{"id":1,"jsonrpc":"2.0","method":"tools/call","params":{"arguments":{"n":12345678901234567890},"name":"write"}}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			f.gated(contract.GateKindApproval, time.Minute, func(n int, w http.ResponseWriter) {
				switch n {
				case 1:
					w.WriteHeader(http.StatusNoContent) // continua stops
				case 2:
					apiFailure(w, http.StatusServiceUnavailable, "unavailable")
				case 3:
					panic(http.ErrAbortHandler) // the answer is lost
				default:
					f.execute(w, tt.args)
				}
			})
			s := startShim(t, f, server.URL)
			s.call(1)
			assert.Equal(t, doneLine(1), s.next())
			sent := server.received(methodToolsCall)
			require.Len(t, sent, 1)
			assert.Equal(t, tt.want, strings.TrimSpace(string(sent[0].line)))

			begin := requireSent[beginRequest](t, f, "begin", 1)
			claim := requireSent[contract.CallClaimRequest](t, f, "claim", 4)
			assert.Equal(t, begin.ClientCallId, claim.ClientCallId)
			assert.Equal(t, begin.ExecutorId, claim.ExecutorId)
			assert.Equal(t, claimWait, time.Duration(*claim.WaitMs)*time.Millisecond)
			assert.Equal(t, "/v1/runs/"+f.run.String()+"/calls/1:claim", f.sent("claim")[0].path)
			end := requireSent[completeRequest](t, f, "complete", 1)
			assert.Equal(t, begin.ClientCallId, end.ClientCallId)
			assert.Empty(t, f.sent("withdraw"))
		})
	}
}

// A decision that is no approval is the answer to the call, and nothing goes upstream.
func TestADecisionThatRunsNothing(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ answer, want string }{
		"reject":           {`"action":"deny","recorded":true,"reason":"It was rejected.","gate":{"kind":"approval","status":"rejected"}`, "It was rejected. Do not call the tool again."},
		"nobody decided":   {`"action":"deny","reason":"Nobody approved it in time.","gate":{"kind":"approval","status":"expired"}`, "Nobody approved it in time."},
		"a result by hand": {`"action":"replay","result":{"content":[{"type":"text","text":"by hand"}],"isError":true}`, "by hand"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			f.gated(contract.GateKindApproval, time.Minute, func(_ int, w http.ResponseWriter) {
				_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":1,%s}`, f.run, tt.answer)
			})
			s := startShim(t, f, server.URL)
			s.call(1)
			assert.Contains(t, s.nextToolError(1), tt.want)
			s.end()
			assert.Empty(t, server.received(methodToolsCall))
			assert.Empty(t, f.sent("withdraw"))
		})
	}
}

// After the hold the agent hears that nothing ran and that it has to repeat the call. The shim
// withdraws the call before, so the next equal call takes the gate over. That one has an id of its
// own, and the number of the call that did not run.
func TestTheHoldEnds(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		kind contract.GateKind
		want []string
		// occurrence is the number of the next equal call.
		occurrence int32
	}{
		{contract.GateKindApproval, []string{"Paused for human approval in Continua. Nothing ran.", "repeat this exact call"}, 1},
		{contract.GateKindDivergence, []string{"Nothing ran.", "differs from the recorded run", "repeat this exact call"}, 1},
		// The write may have run: the agent must not make it another way (#591).
		{contract.GateKindInDoubt, []string{"may have run before", "do not do it another way", "repeat this exact call"}, 2},
	} {
		t.Run(string(tt.kind), func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			f.gated(tt.kind, 300*time.Millisecond, nil)
			s := startShim(t, f, server.URL)
			started := time.Now()
			s.call(1)
			text := s.nextToolError(1)
			assert.GreaterOrEqual(t, time.Since(started), 300*time.Millisecond)
			for _, want := range tt.want {
				assert.Contains(t, text, want)
			}
			first := requireSent[beginRequest](t, f, "begin", 1)
			withdrawn := requireSent[withdrawRequest](t, f, "withdraw", 1)
			assert.Equal(t, first.ClientCallId, withdrawn.ClientCallId)
			assert.Equal(t, first.ExecutorId, withdrawn.ExecutorId)

			s.call(2)
			s.nextToolError(2)
			next := requireSent[beginRequest](t, f, "begin", 2)
			assert.NotEqual(t, first.ClientCallId, next.ClientCallId)
			assert.Equal(t, tt.occurrence, next.Occurrence)
			s.end()
			assert.Empty(t, server.received(methodToolsCall))
			assert.Empty(t, f.sent("complete"))
		})
	}
}

// Until continua has the withdrawal, an equal call would find a holder that lives and open a second
// gate. So it waits.
func TestAnEqualCallWaitsForTheWithdrawal(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	f.gated(contract.GateKindApproval, 50*time.Millisecond, nil)
	gated, withdrawing, release := f.answer, make(chan struct{}), make(chan struct{})
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		if op == "withdraw" && n == 1 {
			close(withdrawing)
			<-release
			return false
		}
		return gated(op, n, w)
	}
	s := startShim(t, f, server.URL)
	s.call(1)
	<-withdrawing
	s.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	s.call(2)
	time.Sleep(100 * time.Millisecond)
	assert.Len(t, f.sent("begin"), 1)
	close(release)
	s.nextToolError(2)
	assert.Len(t, f.sent("begin"), 2)
}

// The calls after one that waits go upstream. An equal one does not: it can be the same call, made
// again by a client that stopped to wait.
func TestACallThatWaitsHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	decided := make(chan struct{})
	f.gated(contract.GateKindApproval, time.Minute, func(_ int, w http.ResponseWriter) {
		<-decided
		f.execute(w, `{"n":1}`)
	})
	gated := f.answer
	f.answer = func(op string, n int, w http.ResponseWriter) bool {
		return (op != "begin" || n == 1) && gated(op, n, w)
	}
	s := startShim(t, f, server.URL, func(cfg *Config) { cfg.BeginWait = 200 * time.Millisecond })
	s.call(1)
	s.send(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"write","arguments":{"n":2}}}`)
	assert.Equal(t, doneLine(2), s.next())
	s.call(3)
	text := s.nextToolError(3)
	assert.Contains(t, text, "This call did not run")
	assert.Contains(t, text, "The first call waits for a decision in Continua")
	close(decided)
	assert.Equal(t, doneLine(1), s.next())
	s.end()
	assert.Len(t, server.received(methodToolsCall), 2)
	assert.Len(t, f.sent("begin"), 2)
}

// A cancel, and the end of the session, end the hold at once, and not the gate.
func TestTheAgentEndsTheHold(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*scene){
		"cancel": func(s *scene) {
			s.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
		},
		"session end": func(s *scene) { _ = s.in.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, server := newFakeContinua(t), newDoneServer(t)
			claimed := make(chan struct{})
			ended := make(chan struct{})
			f.gated(contract.GateKindApproval, time.Hour, func(_ int, w http.ResponseWriter) {
				close(claimed)
				<-ended
			})
			s := startShim(t, f, server.URL)
			s.call(1)
			<-claimed
			started := time.Now()
			end(s)
			begin := requireSent[beginRequest](t, f, "begin", 1)
			assert.Equal(t, begin.ClientCallId, requireSent[withdrawRequest](t, f, "withdraw", 1).ClientCallId)
			close(ended)
			s.end()
			assert.Less(t, time.Since(started), testTimeout/2)
			for line := range s.lines {
				// A client that closed its end can still read.
				assert.Equal(t, "session end", name, "a cancelled call got an answer")
				assert.Contains(t, line, "Nothing ran.")
			}
			assert.Empty(t, server.received(methodToolsCall))
		})
	}
}

// The agent can cancel at the moment of the claim. Then the shim sends the call and records its end,
// or tells continua that it did not send it, and never both: a call that ran and was given back would
// run again. A cancel can also stop a request before the MCP server has it. The shim cannot know
// that, and records that the call may have run.
func TestACancelAtTheClaim(t *testing.T) {
	t.Parallel()
	for i := range 30 {
		server := newDoneServer(t) // one for each call: a stopped request can still arrive late
		f := newFakeContinua(t)
		claimed := make(chan struct{})
		f.gated(contract.GateKindApproval, time.Hour, func(_ int, w http.ResponseWriter) {
			close(claimed)
			time.Sleep(time.Duration(i) * 20 * time.Microsecond)
			f.execute(w, `{"n":1}`)
		})
		s := startShim(t, f, server.URL)
		s.call(1)
		<-claimed
		s.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
		s.end()
		server.CloseClientConnections()
		server.Close() // waits for the request that it has
		ran := len(server.received(methodToolsCall))
		ended := len(f.sent("complete"))
		gaveBack := len(f.sent("withdraw")) + len(f.sent("abandon"))
		if gaveBack > 0 {
			assert.Equal(t, []int{0, 0}, []int{ran, ended}, "the call was given back, and it ran or has an end")
		} else {
			assert.NotZero(t, ended, "the call was sent %d times, and has no end", ran)
		}
	}
}

// Continua lost the shim after a claim whose answer did not arrive, and marked the write in doubt.
// The shim knows that it did not run: it gives the approval back.
func TestAClaimThatIsLostGivesTheApprovalBack(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	f.gated(contract.GateKindApproval, time.Minute, func(_ int, w http.ResponseWriter) {
		_, _ = fmt.Fprintf(w, `{"run_id":%q,"seq":1,"action":"deny","reason":"It may have run.","gate":{"kind":"approval","status":"consumed"}}`, f.run)
	})
	s := startShim(t, f, server.URL)
	s.call(1)
	text := s.nextToolError(1)
	assert.Contains(t, text, "Nothing ran.")
	assert.NotContains(t, text, "may have run")
	requireSent[withdrawRequest](t, f, "withdraw", 1)
	assert.Empty(t, server.received(methodToolsCall))
}

// A run that ended takes no claim, and the agent hears why.
func TestAClaimThatContinuaRefuses(t *testing.T) {
	t.Parallel()
	f, server := newFakeContinua(t), newDoneServer(t)
	f.gated(contract.GateKindApproval, time.Minute, func(_ int, w http.ResponseWriter) {
		apiFailure(w, http.StatusConflict, "run_ended")
	})
	s := startShim(t, f, server.URL)
	s.call(1)
	assert.Contains(t, s.nextToolError(1), "The test says run_ended")
	assert.Len(t, f.sent("claim"), 1)
}

// A write that an armed replay holds names the replay, so that the user knows what to release.
func TestThePauseOfAHeldWriteNamesTheReplay(t *testing.T) {
	t.Parallel()
	replay, own, version := uuid.New(), uuid.New(), int64(1)
	gate := contract.Gate{Kind: contract.GateKindApproval, RunId: own, OriginRunId: replay}
	assert.Contains(t, pausedReason(&gate), "Replay run "+replay.String()+" is armed")
	gate.PolicyVersion = &version // the policy opened it in another run, and this run took it over
	assert.NotContains(t, pausedReason(&gate), "armed")
	assert.NotContains(t, pausedReason(&contract.Gate{Kind: contract.GateKindApproval, RunId: own, OriginRunId: own}), "armed")
}

// relays is an agent that keeps the messages it gets.
type relays struct {
	agent
	mu    sync.Mutex
	lines []string
}

func (r *relays) relay(line []byte, related string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, related+" "+strings.TrimSpace(string(line)))
}

// An agent with a progress token hears at once and every 20 s that its call waits, and nothing
// after the end of the hold.
func TestTheProgressOfACallThatWaits(t *testing.T) {
	t.Parallel()
	for _, token := range []string{`"a"`, `7`, `null`, ``} {
		t.Run(token, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				got := &relays{}
				s := &shim{agent: got, ctx: context.Background()}
				params := `{}`
				if token != "" {
					params = `{"_meta":{"progressToken":` + token + `}}`
				}
				m := parseMessage([]byte(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":` + params + `}`))
				stop := s.showProgress(&call{message: m, meta: m.meta()})
				time.Sleep(50 * time.Second)
				stop()
				time.Sleep(time.Minute)
				if token == "" || token == "null" {
					assert.Empty(t, got.lines)
					return
				}
				require.Len(t, got.lines, 3)
				for i, line := range got.lines {
					id, sent, _ := strings.Cut(line, " ")
					assert.Equal(t, "5", id)
					assert.JSONEq(t, fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/progress","params":{"progressToken":%s,`+
						`"progress":0.00%d,"message":"Waiting for a decision in Continua."}}`, token, i+1), sent)
				}
			})
		})
	}
}
