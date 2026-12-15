package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/continua-ai/continua/internal/journal"
)

// P1. An unmodified client uses the toy server through the shim: every call is a step
// and a span, and tools/list is byte-identical with and without the shim.
func TestP1Capture(t *testing.T) {
	t.Run("tools_list_byte_identical", func(t *testing.T) {
		e := newEnv(t)
		for _, version := range []string{"2025-06-18", "2025-11-25", "2026-07-28"} {
			direct := exchange(t, bin.toy, []string{"--log", e.calls}, version)
			shimmed := exchange(t, bin.continua, e.shimArgs(), version)
			for id, want := range direct {
				if !bytes.Equal(shimmed[id], want) {
					t.Fatalf("%s id %s differs:\n direct %s\n shimmed %s", version, id, want, shimmed[id])
				}
			}
			result(t, "%s: %d responses byte-identical (tools/list %d bytes)", version, len(direct), len(direct["1"]))
		}
	})

	t.Run("python_client", func(t *testing.T) {
		e := newEnv(t)
		e.putPolicy(policy(journal.VerdictAllow))
		probe := filepath.Join(e.dir, "probe.jsonl")
		a := e.startPy([]map[string]any{
			{"list": true},
			{"tool": "read_file", "args": map[string]any{"path": e.counter}},
			{"tool": "append_line", "args": map[string]any{"path": e.counter, "line": "p1-a"}},
			{"tool": "append_line", "args": map[string]any{"path": e.counter, "line": "p1-b"}},
		}, e.shimArgs("--probe", probe), nil)
		ready := a.next("ready", 60*time.Second)
		tools := a.next("tools", 20*time.Second)
		for range 3 {
			if ev := a.next("result", 20*time.Second); ev["is_error"] != false {
				t.Fatalf("call failed: %v", ev)
			}
		}
		a.wait()
		run := e.run(probeRunID(t, probe))
		var keys []string
		for _, st := range run.Steps {
			if st.Status != journal.StatusCompleted {
				t.Fatalf("step %d is %s", st.Seq, st.Status)
			}
			keys = append(keys, st.StepKey)
		}
		spans := e.spans(run.TraceID)
		if len(run.Steps) != 3 || len(spans) != 3 {
			t.Fatalf("want 3 steps and 3 spans, got %d and %v", len(run.Steps), spans)
		}
		if got := e.counterLines(); !slices.Equal(got, []string{"p1-a", "p1-b"}) {
			t.Fatalf("counter %v", got)
		}
		result(t, "protocol %v, tools %v: 3 calls -> 3 steps %v, 3 spans %v", ready["protocol"], tools["names"], keys, spans)
	})

	t.Run("stateless_2026_07_28", func(t *testing.T) {
		e := newEnv(t)
		probe := filepath.Join(e.dir, "probe.jsonl")
		a := startRaw(t, bin.continua, e.shimArgs("--probe", probe))
		// No initialize and no session: the shim depends on neither.
		a.call(1, "append_line", map[string]any{"path": e.counter, "line": "stateless"},
			map[string]any{"traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"})
		line, ok := a.response("1", 20*time.Second)
		if !ok || parseResult(t, line).IsError {
			t.Fatalf("call failed: %s", line)
		}
		run := e.run(probeRunID(t, probe))
		if len(run.Steps) != 1 || run.Steps[0].Status != journal.StatusCompleted {
			t.Fatalf("steps %+v", run.Steps)
		}
		calls := probeEvents(t, probe, "call")
		result(t, "tools/call with no initialize journaled; _meta.traceparent seen by the shim: %v", calls[0]["has_traceparent"])
	})
}

// exchange sends one protocol revision's opening messages to a server and returns the
// response lines by id. 2026-07-28 has no initialize.
func exchange(t *testing.T, name string, args []string, version string) map[string][]byte {
	t.Helper()
	a := startRaw(t, name, args)
	out := map[string][]byte{}
	if version != "2026-07-28" {
		a.send(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"` + version +
			`","capabilities":{},"clientInfo":{"name":"raw","version":"1"}}}`)
		out["0"], _ = a.response("0", 20*time.Second)
		a.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	}
	a.send(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	out["1"], _ = a.response("1", 20*time.Second)
	a.send(`{"jsonrpc":"2.0","id":"p","method":"ping"}`)
	out[`"p"`], _ = a.response(`"p"`, 20*time.Second)
	_ = a.in.Close()
	a.exited(10 * time.Second)
	return out
}

// P2. kill -9 the server during an approval hold, restart, approve: the agent's
// original call returns the result with no error.
func TestP2ServerKillDuringHold(t *testing.T) {
	e := newEnv(t)
	e.putPolicy(policy(journal.VerdictApproval))
	probe := filepath.Join(e.dir, "probe.jsonl")
	a := e.startPy([]map[string]any{
		{"tool": "append_line", "args": map[string]any{"path": e.counter, "line": "p2"}, "progress": true},
	}, e.shimArgs("--hold-for", "120s", "--progress-every", "2s", "--probe", probe), nil)
	a.next("ready", 60*time.Second)
	g := e.pendingGate(journal.GateApproval)

	e.killServer()
	// The server stays down for a while: the hold must outlive the gap.
	time.Sleep(3 * time.Second)
	e.startServer()
	e.decide(g.ID, journal.VerdictApprove, nil)

	ev := a.next("result", 60*time.Second)
	if ev["event"] != "result" || ev["is_error"] != false {
		t.Fatalf("the agent's call failed: %v", ev)
	}
	if got := e.counterLines(); !slices.Equal(got, []string{"p2"}) {
		t.Fatalf("counter %v", got)
	}
	run := e.run(probeRunID(t, probe))
	if len(run.Steps) != 1 || run.Steps[0].Status != journal.StatusCompleted || run.Gates[0].Status != journal.GateConsumed {
		t.Fatalf("steps %+v gates %+v", run.Steps, run.Gates)
	}
	result(t, "original call returned after %.1f s, no error; %v progress notifications; counter %d line",
		ev["elapsed_s"], ev["progress"], len(e.counterLines()))
}

// P3. kill -9 the agent and the shim during a hold, approve, restart and repeat: the
// retried call adopts the gate, and the file has one line.
func TestP3AgentKillDuringHold(t *testing.T) {
	// The Python SDK starts the server in its own session, so killing the agent's process
	// group leaves the shim alive to see EOF. "agent_only" keeps that; "agent_and_shim"
	// kills the shim too. The decision lands at once, racing the shim's exit.
	for _, killShim := range []bool{true, false} {
		name := "agent_only"
		if killShim {
			name = "agent_and_shim"
		}
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.putPolicy(policy(journal.VerdictApproval))
			calls := []map[string]any{{"tool": "append_line", "args": map[string]any{"path": e.counter, "line": "p3"}}}
			probe1, probe2 := filepath.Join(e.dir, "probe1.jsonl"), filepath.Join(e.dir, "probe2.jsonl")
			a := e.startPy(calls, e.shimArgs("--hold-for", "120s", "--probe", probe1), nil)
			a.next("ready", 60*time.Second)
			g := e.pendingGate(journal.GateApproval)
			a.kill()
			if killShim {
				killPID(int(probeEvents(t, probe1, "start")[0]["pid"].(float64)))
			}
			e.decide(g.ID, journal.VerdictApprove, nil)

			b := e.startPy(calls, e.shimArgs("--hold-for", "120s", "--probe", probe2), nil)
			ev := b.next("result", 60*time.Second)
			if ev["event"] != "result" || ev["is_error"] != false {
				t.Fatalf("the retried call failed: %v", ev)
			}
			b.wait()
			if got := e.counterLines(); !slices.Equal(got, []string{"p3"}) {
				t.Fatalf("counter %v", got)
			}
			first, second := e.run(probeRunID(t, probe1)), e.run(probeRunID(t, probe2))
			gate := second.Gates[0]
			firstStatus := first.Steps[0].Status
			// The first shim either lost the race (its step is superseded) or claimed the
			// approval and handed it back (its step failed, abandoned before upstream).
			if gate.ID != g.ID || gate.Status != journal.GateConsumed || second.Steps[0].Status != journal.StatusCompleted ||
				(firstStatus != journal.StatusSuperseded && firstStatus != journal.StatusFailed) {
				t.Fatalf("first %+v second %+v", first.Steps, second)
			}
			result(t, "retried call (new run) adopted gate %s; first step %s; upstream appends %d; counter %d line",
				g.ID, firstStatus, e.upstreamCalls()["append_line"], len(e.counterLines()))
		})
	}
}

// P4. Replay with --replay R: the write tool's external counter does not change, and
// changed arguments open a divergence gate.
func TestP4Replay(t *testing.T) {
	e := newEnv(t)
	e.putPolicy(policy(journal.VerdictAllow))
	task := func(second string) []map[string]any {
		return []map[string]any{
			{"tool": "read_file", "args": map[string]any{"path": e.counter}},
			{"tool": "append_line", "args": map[string]any{"path": e.counter, "line": "p4-a"}},
			{"tool": "append_line", "args": map[string]any{"path": e.counter, "line": second}},
		}
	}
	runWrap := func(extra ...string) []string {
		return append([]string{bin.continua, "run", "--server", e.url, "--name", "p4"}, append(extra, "--")...)
	}
	results := func(a *pyAgent) []map[string]any {
		var out []map[string]any
		for range 3 {
			out = append(out, a.next("result", 30*time.Second))
		}
		a.wait()
		return out
	}

	probeLive := filepath.Join(e.dir, "live.jsonl")
	live := results(e.startPy(task("p4-b"), e.shimArgs("--probe", probeLive), runWrap(), "AGENT_PASS_ENV=1"))
	source := probeRunID(t, probeLive)
	before, upstreamBefore := e.counterLines(), e.upstreamCalls()
	if len(before) != 2 {
		t.Fatalf("live run counter %v", before)
	}

	probeSame := filepath.Join(e.dir, "same.jsonl")
	same := results(e.startPy(task("p4-b"), e.shimArgs("--probe", probeSame), runWrap("--replay", source), "AGENT_PASS_ENV=1"))
	for i := range same {
		if fmt.Sprint(same[i]["structured"]) != fmt.Sprint(live[i]["structured"]) {
			t.Fatalf("replayed result %d %v, recorded %v", i, same[i], live[i])
		}
	}
	replayRun := e.run(probeRunID(t, probeSame))
	for _, st := range replayRun.Steps {
		if st.Status != journal.StatusReplayed {
			t.Fatalf("replay step %d is %s", st.Seq, st.Status)
		}
	}
	if !slices.Equal(e.counterLines(), before) || fmt.Sprint(e.upstreamCalls()) != fmt.Sprint(upstreamBefore) {
		t.Fatalf("replay went upstream: counter %v calls %v", e.counterLines(), e.upstreamCalls())
	}

	probeChanged := filepath.Join(e.dir, "changed.jsonl")
	changed := e.startPy(task("p4-c"), e.shimArgs("--hold-for", "60s", "--probe", probeChanged), runWrap("--replay", source), "AGENT_PASS_ENV=1")
	g := e.pendingGate(journal.GateDivergence)
	if !slices.Equal(e.counterLines(), before) {
		t.Fatalf("a divergent write went upstream: %v", e.counterLines())
	}
	e.decide(g.ID, journal.VerdictReject, nil)
	got := results(changed)
	if got[2]["is_error"] != true {
		t.Fatalf("the rejected divergent call returned %v", got[2])
	}
	if !slices.Equal(e.counterLines(), before) || fmt.Sprint(e.upstreamCalls()) != fmt.Sprint(upstreamBefore) {
		t.Fatalf("counter %v calls %v", e.counterLines(), e.upstreamCalls())
	}
	result(t, "same task: 3/3 replayed, 0 upstream calls, counter %d -> %d; changed argument: divergence gate %s candidates %s, rejected, counter unchanged",
		len(before), len(e.counterLines()), g.ID, g.Candidates)

	// Observation for P7: with the Python SDK's default environment the shim never sees
	// CONTINUA_RUN_ID, so the "replay" makes a new live run.
	probeLost := filepath.Join(e.dir, "lost.jsonl")
	results(e.startPy(task("p4-b"), e.shimArgs("--probe", probeLost), runWrap("--replay", source)))
	start := probeEvents(t, probeLost, "start")[0]
	result(t, "replay bound by environment only, Python default env: shim saw CONTINUA_RUN_ID=%v; writes that went upstream: %d",
		start["has_continua_run_id"], len(e.counterLines())-len(before))
}

// P5. kill -9 at each crash boundary. The outcome matches the crash table, and the
// external counter never counts a write twice.
func TestP5CrashBoundaries(t *testing.T) {
	for _, tc := range []struct {
		point       string
		wantStatus  string // the step after the crash; "" for no step
		wantCounter int    // lines after the crash
	}{
		{"before_begin", "", 0},
		{"after_upstream", journal.StatusInDoubt, 1},
		{"after_complete", journal.StatusCompleted, 1},
	} {
		t.Run("shim_"+tc.point, func(t *testing.T) {
			e := newEnv(t)
			e.putPolicy(policy(journal.VerdictAllow))
			runID := e.createRun(journal.CreateRunRequest{Name: "p5"})
			args := map[string]any{"path": e.counter, "line": "p5"}

			a := startRaw(t, bin.continua, e.shimArgs("--run-id", runID), "CONTINUA_SHIM_CRASH="+tc.point)
			a.initialize("2025-11-25")
			a.call(1, "append_line", args, nil)
			if line, ok := a.response("1", 20*time.Second); ok {
				t.Fatalf("the shim answered before its crash: %s", line)
			}
			if ws := a.exited(10 * time.Second); ws.Signal() != syscall.SIGKILL {
				t.Fatalf("shim exit %v, want SIGKILL", ws)
			}
			afterCrash := ""
			e.eventually(10*time.Second, "the step to settle", func() bool {
				run := e.run(runID)
				if tc.wantStatus == "" {
					return len(run.Steps) == 0
				}
				if len(run.Steps) == 1 {
					afterCrash = run.Steps[0].Status
				}
				return afterCrash == tc.wantStatus
			})
			if n := len(e.counterLines()); n != tc.wantCounter {
				t.Fatalf("counter %d after the crash, want %d", n, tc.wantCounter)
			}

			// Resume: a new shim on the same run repeats the call.
			b := startRaw(t, bin.continua, e.shimArgs("--run-id", runID, "--hold-for", "30s"))
			b.initialize("2025-11-25")
			b.call(1, "append_line", args, nil)
			resumed := "executed"
			switch tc.point {
			case "after_upstream":
				g := e.pendingGate(journal.GateInDoubt)
				if n := len(e.counterLines()); n != 1 {
					t.Fatalf("an in-doubt write re-ran by itself: counter %d", n)
				}
				e.decide(g.ID, journal.VerdictSupplyResult,
					json.RawMessage(`{"content":[{"type":"text","text":"checked by hand: done"}],"isError":false}`))
				resumed = "in_doubt gate " + g.ID + ", decided supply_result"
			case "after_complete":
				resumed = "recorded result returned"
			}
			line, ok := b.response("1", 30*time.Second)
			if !ok || parseResult(t, line).IsError {
				t.Fatalf("resumed call failed: %s", line)
			}
			calls := e.upstreamCalls()["append_line"]
			if n := len(e.counterLines()); n != 1 || calls != 1 {
				t.Fatalf("counter %d, upstream appends %d: a write counted twice", n, calls)
			}
			result(t, "after crash: step %q, counter %d; resume: %s; final counter 1, upstream appends 1",
				afterCrash, tc.wantCounter, resumed)
		})
	}

	t.Run("server_after_begin_commit", func(t *testing.T) {
		e := newEnv(t, "CONTINUA_JOURNAL_CRASH=after_begin_commit")
		runID := e.createRun(journal.CreateRunRequest{Name: "p5"})
		a := startRaw(t, bin.continua, e.shimArgs("--run-id", runID, "--server-retry", "60s"))
		a.initialize("2025-11-25")
		a.call(1, "append_line", map[string]any{"path": e.counter, "line": "p5"}, nil)
		e.waitServerExit(20 * time.Second)
		if n := len(e.counterLines()); n != 0 {
			t.Fatalf("counter %d before the restart", n)
		}
		e.startServer()
		line, ok := a.response("1", 60*time.Second)
		if !ok || parseResult(t, line).IsError {
			t.Fatalf("call failed: %s", line)
		}
		run := e.run(runID)
		if n := len(e.counterLines()); n != 1 || len(run.Steps) != 1 || run.Steps[0].Status != journal.StatusCompleted {
			t.Fatalf("counter %d steps %+v", n, run.Steps)
		}
		result(t, "server SIGKILL after the begin commit: the shim retried begin with the same client_call_id, executed once; step completed, counter 1")
	})

	t.Run("server_during_upstream", func(t *testing.T) {
		e := newEnv(t)
		runID := e.createRun(journal.CreateRunRequest{Name: "p5"})
		a := startRaw(t, bin.continua, e.shimArgs("--run-id", runID, "--server-retry", "60s"))
		a.initialize("2025-11-25")
		a.call(1, "append_line", map[string]any{"path": e.counter, "line": "p5", "sleep_ms": 3000}, nil)
		e.eventually(10*time.Second, "the step to run", func() bool {
			run := e.run(runID)
			return len(run.Steps) == 1 && run.Steps[0].Status == journal.StatusRunning
		})
		e.killServer()
		e.startServer()
		line, ok := a.response("1", 60*time.Second)
		if !ok || parseResult(t, line).IsError {
			t.Fatalf("call failed: %s", line)
		}
		run := e.run(runID)
		if n := len(e.counterLines()); n != 1 || run.Steps[0].Status != journal.StatusCompleted {
			t.Fatalf("counter %d step %+v", n, run.Steps[0])
		}
		result(t, "server SIGKILL during the upstream call: the live shim completed the step after the restart; status %s (no in_doubt), counter 1",
			run.Steps[0].Status)
	})
}

func (e *env) waitServerExit(timeout time.Duration) {
	e.t.Helper()
	done := make(chan struct{})
	go func() {
		_ = e.srv.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		e.t.Fatalf("server did not exit after %s", timeout)
	}
}

// P6. Undo from step 1 through a live shim, with a crash after the first compensation:
// reverse completion order, the same key dedupes the retry, a second click does nothing.
func TestP6Undo(t *testing.T) {
	e := newEnv(t)
	e.putPolicy(policy(journal.VerdictAllow))
	runID := e.createRun(journal.CreateRunRequest{Name: "p6"})
	a := startRaw(t, bin.continua, e.shimArgs("--run-id", runID), "CONTINUA_SHIM_CRASH=undo_after_upstream")
	a.initialize("2025-11-25")
	// "a" begins first and finishes after "b": completion order b, a, c.
	a.call(1, "append_line", map[string]any{"path": e.counter, "line": "a", "sleep_ms": 800}, nil)
	e.eventually(10*time.Second, "step 1 to begin", func() bool { return len(e.run(runID).Steps) == 1 })
	a.call(2, "append_line", map[string]any{"path": e.counter, "line": "b"}, nil)
	for _, id := range []string{"1", "2"} {
		if line, ok := a.response(id, 20*time.Second); !ok || parseResult(t, line).IsError {
			t.Fatalf("call %s failed: %s", id, line)
		}
	}
	a.call(3, "append_line", map[string]any{"path": e.counter, "line": "c"}, nil)
	if line, ok := a.response("3", 20*time.Second); !ok || parseResult(t, line).IsError {
		t.Fatalf("call 3 failed: %s", line)
	}
	order := map[string]int64{}
	for _, st := range e.run(runID).Steps {
		var args struct{ Line string }
		_ = json.Unmarshal(st.Input, &args)
		order[args.Line] = *st.CompletionOrd
	}
	dry, err := e.client.Undo(e.ctx(), runID, journal.UndoRequest{FromSeq: 1, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.client.Undo(e.ctx(), runID, journal.UndoRequest{FromSeq: 1}); err != nil {
		t.Fatal(err)
	}
	if ws := a.exited(20 * time.Second); ws.Signal() != syscall.SIGKILL {
		t.Fatalf("shim exit %v, want SIGKILL after the first compensation", ws)
	}
	ledgerAfterCrash := ledger(t, e)

	b := startRaw(t, bin.continua, e.shimArgs())
	b.initialize("2025-11-25")
	e.eventually(30*time.Second, "every compensation to complete", func() bool {
		n := 0
		for _, st := range e.run(runID).Steps {
			if st.Kind == "undo" && st.Status == journal.StatusCompleted {
				n++
			}
		}
		return n == 3
	})
	got := ledger(t, e)
	want := []string{"c\tapplied", "c\tdeduped", "a\tapplied", "b\tapplied"}
	if !slices.Equal(got, want) {
		t.Fatalf("ledger %v, want %v", got, want)
	}
	if lines := e.counterLines(); len(lines) != 0 {
		t.Fatalf("counter %v after undo", lines)
	}
	steps := len(e.run(runID).Steps)
	second, err := e.client.Undo(e.ctx(), runID, journal.UndoRequest{FromSeq: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range second {
		if item.State != journal.StatusCompleted {
			t.Fatalf("second click: %+v", second)
		}
	}
	// Give the live shim a poll cycle: nothing new may run.
	time.Sleep(time.Second)
	if n := len(e.run(runID).Steps); n != steps || !slices.Equal(ledger(t, e), want) {
		t.Fatalf("second click changed something: %d steps, ledger %v", n, ledger(t, e))
	}
	var plan []string
	var planSeqs []int64
	for _, item := range dry {
		plan = append(plan, fmt.Sprintf("seq%d(ord%d)", item.Seq, item.CompletionOrd))
		planSeqs = append(planSeqs, item.Seq)
	}
	// Begin order is a=1, b=2, c=3; completion order b, a, c. Reverse seq order would be
	// 3, 2, 1.
	if !slices.Equal(planSeqs, []int64{3, 1, 2}) {
		t.Fatalf("plan %v, want reverse completion order seq 3, 1, 2", plan)
	}
	result(t, "completion order %v; plan %v; ledger after crash %v; final ledger %v; second click: no new step",
		order, plan, ledgerAfterCrash, got)
}

// ledger returns "line\tstatus" for each delete_line the toy server ran.
func ledger(t *testing.T, e *env) []string {
	t.Helper()
	data, err := os.ReadFile(e.counter + ".undo.log")
	if err != nil {
		return nil
	}
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if f := strings.Split(l, "\t"); len(f) == 3 {
			out = append(out, f[1]+"\t"+f[2])
		}
	}
	return out
}

func probeEvents(t *testing.T, path, event string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read probe: %v", err)
	}
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var ev map[string]any
		if json.Unmarshal([]byte(line), &ev) == nil && ev["event"] == event {
			out = append(out, ev)
		}
	}
	return out
}

func probeRunID(t *testing.T, path string) string {
	t.Helper()
	runs := probeEvents(t, path, "run")
	if len(runs) == 0 {
		t.Fatalf("no run in %s", path)
	}
	return runs[0]["run_id"].(string)
}
