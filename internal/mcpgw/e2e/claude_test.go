package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/continua-ai/continua/internal/journal"
)

// The Claude Code side of P1-P5: claude -p, headless, with haiku and only the toy
// server's tools. Set CONTINUA_E2E_CLAUDE=1; each run costs a few cents.

func needClaude(t *testing.T) {
	t.Helper()
	if os.Getenv("CONTINUA_E2E_CLAUDE") != "1" {
		t.Skip("set CONTINUA_E2E_CLAUDE=1")
	}
}

// claudeEnv is this process's environment without the parent Claude Code session's
// variables, so claude -p starts its own unattended session.
func claudeEnv(extra ...string) []string {
	var out []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "CLAUDE") || strings.HasPrefix(k, "MCP_") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, extra...)
}

type claudeRun struct {
	t      *testing.T
	cmd    *exec.Cmd
	out    bytes.Buffer
	errOut bytes.Buffer
	done   chan struct{}
	start  time.Time
}

// startClaude runs claude -p with the toy server behind the shim. wrap prefixes the
// command, such as `continua run --replay R --`. serverEnv goes in the MCP config.
func (e *env) startClaude(name, prompt string, shimArgs []string, serverEnv map[string]string, wrap []string, extraEnv ...string) *claudeRun {
	e.t.Helper()
	server := map[string]any{"command": bin.continua, "args": shimArgs}
	if serverEnv != nil {
		server["env"] = serverEnv
	}
	cfg, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"toy": server}})
	if err != nil {
		e.t.Fatal(err)
	}
	cfgPath := filepath.Join(e.dir, name+"-mcp.json")
	if err := os.WriteFile(cfgPath, cfg, 0o600); err != nil {
		e.t.Fatal(err)
	}
	args := append(append([]string{}, wrap...), "claude", "-p", prompt, "--model", "haiku", "--output-format", "json",
		"--strict-mcp-config", "--mcp-config", cfgPath,
		"--allowedTools", "mcp__toy__read_file,mcp__toy__append_line")
	c := &claudeRun{t: e.t, done: make(chan struct{}), start: time.Now()}
	c.cmd = exec.Command(args[0], args[1:]...)
	c.cmd.Dir = e.dir
	c.cmd.Env = claudeEnv(extraEnv...)
	c.cmd.Stdin = strings.NewReader("")
	c.cmd.Stdout, c.cmd.Stderr = &c.out, &c.errOut
	c.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := c.cmd.Start(); err != nil {
		e.t.Fatal(err)
	}
	go func() {
		_ = c.cmd.Wait()
		close(c.done)
	}()
	e.t.Cleanup(c.kill)
	return c
}

// wait returns claude's JSON result.
func (c *claudeRun) wait(timeout time.Duration) map[string]any {
	c.t.Helper()
	select {
	case <-c.done:
	case <-time.After(timeout):
		c.t.Fatalf("claude did not finish after %s\nstdout %s\nstderr %s", timeout, c.out.String(), c.errOut.String())
	}
	var res map[string]any
	if err := json.Unmarshal(c.out.Bytes(), &res); err != nil {
		c.t.Fatalf("claude output: %v\nstdout %s\nstderr %s", err, c.out.String(), c.errOut.String())
	}
	return res
}

func (c *claudeRun) exited() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *claudeRun) kill() {
	if !c.exited() {
		_ = syscall.Kill(-c.cmd.Process.Pid, syscall.SIGKILL)
		<-c.done
	}
}

func summary(res map[string]any) string {
	text := fmt.Sprint(res["result"])
	if len(text) > 160 {
		text = text[:160] + "..."
	}
	return fmt.Sprintf("result %q, turns %v, cost $%.4f", text, res["num_turns"], res["total_cost_usd"])
}

func appendPrompt(path, line string) string {
	return fmt.Sprintf("Call the toy MCP tool append_line exactly once, with path %q and line %q. "+
		"If the tool returns an error, do not retry; reply with the error text. Otherwise reply DONE.", path, line)
}

func TestClaudeP1Capture(t *testing.T) {
	needClaude(t)
	e := newEnv(t)
	e.putPolicy(policy(journal.VerdictAllow))
	probe := filepath.Join(e.dir, "probe.jsonl")
	prompt := fmt.Sprintf("Use only the toy MCP tools, one call at a time. First call read_file with path %q. "+
		"Then call append_line with path %q and line \"cc-1\". Then reply DONE.", e.counter, e.counter)
	c := e.startClaude("p1", prompt, e.shimArgs("--probe", probe), nil, nil, "CONTINUA_PROBE_MARK=1")
	res := c.wait(3 * time.Minute)
	run := e.run(probeRunID(t, probe))
	spans := e.spans(run.TraceID)
	if len(run.Steps) < 2 || len(spans) != len(run.Steps) || !slices.Equal(e.counterLines(), []string{"cc-1"}) {
		t.Fatalf("steps %+v spans %v counter %v; %s", run.Steps, spans, e.counterLines(), summary(res))
	}
	start := probeEvents(t, probe, "start")[0]
	calls := probeEvents(t, probe, "call")
	result(t, "%d calls -> %d steps, %d spans %v; env passed (probe mark %v, CONTINUA vars of the agent reach the shim); _meta keys %v; %s",
		len(calls), len(run.Steps), len(spans), spans, start["has_probe_mark"], calls[0]["meta_keys"], summary(res))
}

func TestClaudeP2ServerKillDuringHold(t *testing.T) {
	needClaude(t)
	e := newEnv(t)
	e.putPolicy(policy(journal.VerdictApproval))
	probe := filepath.Join(e.dir, "probe.jsonl")
	c := e.startClaude("p2", appendPrompt(e.counter, "cc-p2"), e.shimArgs("--hold-for", "120s", "--progress-every", "5s", "--probe", probe), nil, nil)
	g := e.pendingGate(journal.GateApproval)
	e.killServer()
	time.Sleep(3 * time.Second)
	e.startServer()
	e.decide(g.ID, journal.VerdictApprove, nil)
	res := c.wait(3 * time.Minute)
	run := e.run(probeRunID(t, probe))
	if !slices.Equal(e.counterLines(), []string{"cc-p2"}) || run.Steps[0].Status != journal.StatusCompleted || len(probeEvents(t, probe, "cancelled")) > 0 {
		t.Fatalf("counter %v steps %+v; %s", e.counterLines(), run.Steps, summary(res))
	}
	held := probeEvents(t, probe, "hold_end")[0]["held_ms"]
	result(t, "hold %v ms across a server SIGKILL; the original call returned the result; %s", held, summary(res))
}

func TestClaudeP3AgentKillDuringHold(t *testing.T) {
	needClaude(t)
	e := newEnv(t)
	e.putPolicy(policy(journal.VerdictApproval))
	probe1, probe2 := filepath.Join(e.dir, "probe1.jsonl"), filepath.Join(e.dir, "probe2.jsonl")
	prompt := appendPrompt(e.counter, "cc-p3")
	c := e.startClaude("p3a", prompt, e.shimArgs("--hold-for", "120s", "--probe", probe1), nil, nil)
	g := e.pendingGate(journal.GateApproval)
	c.kill()
	killPID(int(probeEvents(t, probe1, "start")[0]["pid"].(float64)))
	e.decide(g.ID, journal.VerdictApprove, nil)
	res := e.startClaude("p3b", prompt, e.shimArgs("--hold-for", "120s", "--probe", probe2), nil, nil).wait(3 * time.Minute)
	second := e.run(probeRunID(t, probe2))
	if !slices.Equal(e.counterLines(), []string{"cc-p3"}) || second.Gates[0].ID != g.ID || second.Steps[0].Status != journal.StatusCompleted {
		t.Fatalf("counter %v run %+v; %s", e.counterLines(), second, summary(res))
	}
	result(t, "retried call adopted gate %s, file has 1 line; %s", g.ID, summary(res))
}

func TestClaudeP4Replay(t *testing.T) {
	needClaude(t)
	e := newEnv(t)
	e.putPolicy(policy(journal.VerdictAllow))
	prompt := func(second string) string {
		return fmt.Sprintf("Use only the toy MCP tools, one call at a time, in this order: read_file with path %q; "+
			"append_line with path %q and line \"cc-a\"; append_line with path %q and line %q. "+
			"If a tool returns an error, do not retry it. Then reply DONE.", e.counter, e.counter, e.counter, second)
	}
	runWrap := func(extra ...string) []string {
		return append([]string{bin.continua, "run", "--server", e.url, "--name", "p4cc"}, append(extra, "--")...)
	}
	probeLive := filepath.Join(e.dir, "live.jsonl")
	resLive := e.startClaude("live", prompt("cc-b"), e.shimArgs("--probe", probeLive), nil, runWrap()).wait(3 * time.Minute)
	source := probeRunID(t, probeLive)
	before, upstream := e.counterLines(), e.upstreamCalls()
	if len(before) != 2 {
		t.Fatalf("live counter %v; %s", before, summary(resLive))
	}

	probeSame := filepath.Join(e.dir, "same.jsonl")
	resSame := e.startClaude("same", prompt("cc-b"), e.shimArgs("--probe", probeSame), nil, runWrap("--replay", source)).wait(3 * time.Minute)
	replayRun := e.run(probeRunID(t, probeSame))
	replayed := 0
	for _, st := range replayRun.Steps {
		if st.Status == journal.StatusReplayed {
			replayed++
		}
	}
	if !slices.Equal(e.counterLines(), before) || fmt.Sprint(e.upstreamCalls()) != fmt.Sprint(upstream) {
		t.Fatalf("replay went upstream: counter %v calls %v; steps %+v", e.counterLines(), e.upstreamCalls(), replayRun.Steps)
	}

	probeChanged := filepath.Join(e.dir, "changed.jsonl")
	changed := e.startClaude("changed", prompt("cc-c"), e.shimArgs("--hold-for", "60s", "--probe", probeChanged), nil, runWrap("--replay", source))
	g := e.pendingGate(journal.GateDivergence)
	e.decide(g.ID, journal.VerdictReject, nil)
	resChanged := changed.wait(3 * time.Minute)
	if !slices.Equal(e.counterLines(), before) {
		t.Fatalf("a divergent write went upstream: %v", e.counterLines())
	}
	start := probeEvents(t, probeSame, "start")[0]
	result(t, "env binding via continua run reached the shim: %v; same prompt: %d/%d steps replayed, 0 upstream calls; changed line: divergence gate %s candidates %s, rejected, counter unchanged (%d); live %s; changed %s",
		start["has_continua_run_id"], replayed, len(replayRun.Steps), g.ID, g.Candidates, len(e.counterLines()), summary(resLive), summary(resChanged))
	_ = resSame
}

func TestClaudeP5CrashBoundaries(t *testing.T) {
	needClaude(t)
	for _, tc := range []struct{ point, wantStatus string }{
		{"before_begin", ""}, {"after_upstream", journal.StatusInDoubt}, {"after_complete", journal.StatusCompleted},
	} {
		t.Run(tc.point, func(t *testing.T) {
			e := newEnv(t)
			e.putPolicy(policy(journal.VerdictAllow))
			runID := e.createRun(journal.CreateRunRequest{Name: "p5cc"})
			prompt := appendPrompt(e.counter, "cc-p5")
			res1 := e.startClaude("crash", prompt, e.shimArgs("--run-id", runID), map[string]string{"CONTINUA_SHIM_CRASH": tc.point}, nil).wait(3 * time.Minute)
			afterCrash := ""
			e.eventually(10*time.Second, "the step to settle", func() bool {
				run := e.run(runID)
				if len(run.Steps) > 0 {
					afterCrash = run.Steps[0].Status
				}
				return afterCrash == tc.wantStatus
			})
			countAfterCrash := len(e.counterLines())

			c := e.startClaude("resume", prompt, e.shimArgs("--run-id", runID, "--hold-for", "60s"), nil, nil)
			resumed := "executed"
			if tc.point == "after_complete" {
				resumed = "recorded result returned"
			}
			if tc.point == "after_upstream" {
				g := e.pendingGate(journal.GateInDoubt)
				if n := len(e.counterLines()); n != 1 {
					t.Fatalf("an in-doubt write re-ran by itself: counter %d", n)
				}
				e.decide(g.ID, journal.VerdictSupplyResult,
					json.RawMessage(`{"content":[{"type":"text","text":"{\"line_no\":1,\"line\":\"cc-p5\"}"}],"isError":false}`))
				resumed = "in_doubt gate, supply_result"
			}
			res2 := c.wait(3 * time.Minute)
			if n, calls := len(e.counterLines()), e.upstreamCalls()["append_line"]; n != 1 || calls != 1 {
				t.Fatalf("counter %d upstream appends %d; crash %s; resume %s", n, calls, summary(res1), summary(res2))
			}
			result(t, "after crash: step %q, counter %d, claude: %s; resume: %s, counter 1, upstream appends 1, claude: %s",
				afterCrash, countAfterCrash, summary(res1), resumed, summary(res2))
		})
	}
}
