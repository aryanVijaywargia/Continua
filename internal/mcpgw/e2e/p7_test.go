package e2e

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/continua-ai/continua/internal/journal"
)

// P7. How long each client keeps a held call open, with and without progress
// notifications, and what reaches the shim: the environment and _meta. A gate is never
// decided here; the shim's hold budget is the cap of each measurement.

const (
	pythonHoldCap = 90 * time.Second
	claudeHoldCap = 200 * time.Second
)

func TestP7PythonHold(t *testing.T) {
	for _, tc := range []struct {
		name string
		call map[string]any
	}{
		{"default_no_progress", map[string]any{}},
		{"default_progress", map[string]any{"progress": true}},
		{"read_timeout_10s", map[string]any{"timeout_s": 10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.putPolicy(policy(journal.VerdictApproval))
			probe := filepath.Join(e.dir, "probe.jsonl")
			call := map[string]any{"tool": "append_line", "args": map[string]any{"path": e.counter, "line": "p7"}}
			for k, v := range tc.call {
				call[k] = v
			}
			hold := fmt.Sprintf("%ds", int(pythonHoldCap.Seconds()))
			a := e.startPy([]map[string]any{call}, e.shimArgs("--hold-for", hold, "--progress-every", "5s", "--probe", probe), nil)
			a.next("ready", 60*time.Second)
			ev := a.next("result", pythonHoldCap+30*time.Second)
			a.wait()
			result(t, "client saw %s after %.1f s (%v progress, error %v); shim: %s",
				ev["event"], ev["elapsed_s"], ev["progress"], firstOf(ev, "error", "text"), holdSummary(t, probe))
		})
	}
}

func TestP7ClaudeHold(t *testing.T) {
	needClaude(t)
	for _, progressEvery := range []string{"0s", "5s"} {
		t.Run("progress_every_"+progressEvery, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.putPolicy(policy(journal.VerdictApproval))
			probe := filepath.Join(e.dir, "probe.jsonl")
			hold := fmt.Sprintf("%ds", int(claudeHoldCap.Seconds()))
			c := e.startClaude("p7", appendPrompt(e.counter, "p7"),
				e.shimArgs("--hold-for", hold, "--progress-every", progressEvery, "--probe", probe), nil, nil)
			res := c.wait(claudeHoldCap + 2*time.Minute)
			calls := probeEvents(t, probe, "call")
			result(t, "%d tools/call (progressToken sent %v, traceparent %v, _meta keys %v); shim: %s; %s",
				len(calls), calls[0]["has_progress_token"], calls[0]["has_traceparent"], calls[0]["meta_keys"],
				holdSummary(t, probe), summary(res))
		})
	}
}

// holdSummary reports, from a shim probe, how each hold ended and when the agent left.
func holdSummary(t *testing.T, probe string) string {
	t.Helper()
	var parts []string
	for _, ev := range probeEvents(t, probe, "hold_end") {
		parts = append(parts, fmt.Sprintf("hold ended %v after %v ms", ev["reason"], ev["held_ms"]))
	}
	starts := probeEvents(t, probe, "hold_start")
	for _, name := range []string{"cancelled", "agent_eof"} {
		for _, ev := range probeEvents(t, probe, name) {
			if len(starts) > 0 {
				parts = append(parts, fmt.Sprintf("%s at +%.0f ms", name, ev["t_ms"].(float64)-starts[0]["t_ms"].(float64)))
			}
		}
	}
	return strings.Join(parts, ", ")
}

func firstOf(ev map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := ev[k]; ok {
			return v
		}
	}
	return nil
}
