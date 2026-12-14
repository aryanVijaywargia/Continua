// Package mcpgw is the engine v2 prototype's stdio MCP gateway (#579, design 2.2): a
// shim that runs the real MCP server as its child and proxies newline-delimited
// JSON-RPC byte for byte, intercepting only tools/call. It reads no initialize and no
// session id, so it passes the initialize-based revisions and the 2026-07-28 one alike.
// It never opens the SQLite file: each call goes through the journal's HTTP API.
package mcpgw

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/journal"
)

// Config configures one shim.
type Config struct {
	// Name is the server name in call keys and policy.
	Name    string
	Command []string
	Journal *journal.Client
	// RunID binds the shim to a run. Empty: the shim creates one run on its first call.
	RunID string
	// HoldFor is how long a call waits on a gate before it fails with "repeat this call".
	HoldFor time.Duration
	// ProgressEvery is the progress notification interval while holding, for a call
	// that sent a progress token.
	ProgressEvery time.Duration
	// ServerRetry is how long a call retries a server that does not answer before the
	// shim fails closed.
	ServerRetry time.Duration
	// ProbePath, when set, gets one JSON line per observation (client matrix, P7).
	ProbePath string
	// Crash is a test hook: the shim SIGKILLs itself at this point.
	Crash string

	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

const (
	failClosedText = "Continua is not running; start `continua serve`. Nothing ran."
	pausedText     = "Paused for human approval in Continua (gate %s). Nothing ran. After approval, repeat this exact call. " +
		"Do not use another tool for this action."
)

type rpc struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
}

type shim struct {
	cfg        Config
	ctx        context.Context
	executorID string
	start      time.Time
	childIn    io.Writer
	ready      chan struct{}
	readyOnce  sync.Once

	outMu sync.Mutex
	inMu  sync.Mutex

	mu      sync.Mutex
	runID   string
	pending map[string]chan []byte
	holds   map[string]context.CancelFunc
	occ     map[string]int
	calls   int64

	probeMu sync.Mutex
	// inflight counts calls sent upstream whose result is not recorded yet.
	inflight sync.WaitGroup
}

// Run runs the shim until the agent closes stdin or the child exits.
func Run(ctx context.Context, cfg Config) error {
	sh := &shim{
		cfg: cfg, executorID: "x_" + uuid.NewString(), start: time.Now(), ready: make(chan struct{}),
		pending: map[string]chan []byte{}, holds: map[string]context.CancelFunc{}, occ: map[string]int{},
	}
	cmd := exec.Command(cfg.Command[0], cfg.Command[1:]...)
	// The child gets the agent's environment and working directory: Continua stores no
	// upstream credential.
	cmd.Env = os.Environ()
	cmd.Stderr = cfg.Stderr
	childIn, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	childOut, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start %s: %w", cfg.Command[0], err)
	}
	sh.childIn = childIn
	sh.probe("start", map[string]any{
		"pid": os.Getpid(), "env_count": len(os.Environ()),
		"has_continua_run_id": os.Getenv("CONTINUA_RUN_ID") != "", "has_traceparent": os.Getenv("TRACEPARENT") != "",
		"has_probe_mark": os.Getenv("CONTINUA_PROBE_MARK") != "", "has_home": os.Getenv("HOME") != "",
	})

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sh.ctx = ctx
	go sh.attachLoop(ctx)
	go sh.undoLoop(ctx)

	childDone := make(chan struct{})
	go func() {
		defer close(childDone)
		sh.readChild(childOut)
	}()
	agentDone := make(chan struct{})
	go func() {
		defer close(agentDone)
		sh.readAgent(cfg.Stdin)
	}()
	select {
	case <-agentDone:
		sh.probe("agent_eof", nil)
		_ = childIn.Close()
		select {
		case <-childDone:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-childDone
		}
	case <-childDone:
		sh.probe("child_exit", nil)
	}
	// Record the results of calls that went upstream before exiting, for up to 10 s.
	recorded := make(chan struct{})
	go func() {
		sh.inflight.Wait()
		close(recorded)
	}()
	select {
	case <-recorded:
	case <-time.After(10 * time.Second):
	}
	cancel()
	return cmd.Wait()
}

func (sh *shim) readAgent(r io.Reader) {
	br := bufio.NewReaderSize(r, 1<<20)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			sh.fromAgent(line)
		}
		if err != nil {
			return
		}
	}
}

func (sh *shim) fromAgent(line []byte) {
	msg, ok := parse(line)
	switch {
	case ok && msg.Method == "tools/call" && len(msg.ID) > 0:
		go sh.call(line, msg)
		return
	case ok && msg.Method == "notifications/cancelled":
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		sh.probe("cancelled", map[string]any{"request_id": idKey(p.RequestID)})
		// A hold the agent cancels ends here; the gate stays pending. The child never saw
		// the request, so it gets no cancellation.
		if sh.cancelHold(idKey(p.RequestID)) {
			return
		}
	}
	sh.toChild(line)
}

func (sh *shim) readChild(r io.Reader) {
	br := bufio.NewReaderSize(r, 1<<20)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			sh.readyOnce.Do(func() { close(sh.ready) })
			if msg, ok := parse(line); ok && msg.Method == "" && len(msg.ID) > 0 {
				if ch := sh.takePending(idKey(msg.ID)); ch != nil {
					ch <- line
					continue
				}
			}
			sh.toAgent(line)
		}
		if err != nil {
			return
		}
	}
}

// call journals one tools/call and answers the agent.
func (sh *shim) call(line []byte, msg rpc) {
	var p struct {
		Name      string                     `json:"name"`
		Arguments json.RawMessage            `json:"arguments"`
		Meta      map[string]json.RawMessage `json:"_meta"`
	}
	_ = json.Unmarshal(msg.Params, &p)
	metaKeys := make([]string, 0, len(p.Meta))
	for k := range p.Meta {
		metaKeys = append(metaKeys, k)
	}
	sh.probe("call", map[string]any{
		"tool": p.Name, "meta_keys": metaKeys, "has_progress_token": p.Meta["progressToken"] != nil,
		"has_traceparent": p.Meta["traceparent"] != nil,
	})
	sh.crash("before_begin")

	args := p.Arguments
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	hash, err := journal.ArgsHash(args)
	if err != nil {
		sh.replyError(msg.ID, "Continua could not read the arguments: "+err.Error()+". Nothing ran.")
		return
	}
	key := idKey(msg.ID)
	ctx, cancel := context.WithCancel(sh.ctx)
	defer cancel()
	sh.setHold(key, cancel)
	defer sh.cancelHold(key)

	runID, err := sh.run(ctx)
	if err != nil {
		sh.replyError(msg.ID, failClosedText)
		return
	}
	sh.mu.Lock()
	callKey := journal.CallKey(sh.cfg.Name, p.Name, hash)
	sh.occ[callKey]++
	sh.calls++
	req := journal.BeginRequest{
		ClientCallID: fmt.Sprintf("%s/%d", sh.executorID, sh.calls), ExecutorID: sh.executorID,
		Server: sh.cfg.Name, Tool: p.Name, Args: args, Occurrence: sh.occ[callKey],
	}
	sh.mu.Unlock()

	for {
		resp, err := sh.begin(ctx, runID, req)
		if ctx.Err() != nil {
			return // the agent cancelled the call: it expects no answer
		}
		if err != nil {
			slog.Warn("shim_begin_failed", "err", err)
			sh.replyError(msg.ID, failClosedText)
			return
		}
		switch resp.Action {
		case journal.ActionExecute:
			if ctx.Err() != nil {
				// The agent went away while the call was claimed: release it, unsent.
				if err := sh.cfg.Journal.Abandon(context.WithoutCancel(ctx), runID, resp.Seq, req.ClientCallID); err != nil {
					slog.Warn("shim_abandon_failed", "err", err)
				}
				return
			}
			// From here a cancellation goes to the child, which has the request.
			sh.dropHold(key)
			sh.inflight.Add(1)
			defer sh.inflight.Done()
			out := sh.upstream(line, key)
			sh.crash("after_upstream")
			result, isError := toolResult(out)
			sh.complete(runID, resp.Seq, journal.CompleteRequest{ClientCallID: req.ClientCallID, Result: result, IsError: isError})
			sh.crash("after_complete")
			sh.toAgent(out)
			return
		case journal.ActionReplay:
			sh.toAgent(resultLine(msg.ID, resp.Result))
			return
		case journal.ActionDeny:
			sh.replyError(msg.ID, "Continua stopped this call: "+resp.Reason+". Nothing ran.")
			return
		case journal.ActionWait:
			decided := sh.hold(ctx, resp.Gate, p.Meta["progressToken"])
			if ctx.Err() != nil {
				return
			}
			if !decided {
				sh.replyError(msg.ID, fmt.Sprintf(pausedText, resp.Gate.ID))
				return
			}
			// Decided: begin again with the same client_call_id to claim the decision.
		default:
			sh.replyError(msg.ID, "Continua answered "+resp.Action+". Nothing ran.")
			return
		}
	}
}

// hold keeps the agent's call open while the gate is pending, sending progress when the
// agent gave a progress token. A server that restarts is waited for: the hold
// re-attaches to the gate. It returns false when the hold budget ends or ctx does.
func (sh *shim) hold(ctx context.Context, g *journal.Gate, token json.RawMessage) bool {
	start := time.Now()
	deadline := start.Add(sh.cfg.HoldFor)
	sh.probe("hold_start", map[string]any{"gate": g.ID, "kind": g.Kind})
	progress := 0
	lastProgress := start
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			sh.probe("hold_end", map[string]any{"gate": g.ID, "reason": "budget", "held_ms": time.Since(start).Milliseconds()})
			return false
		}
		waitFor := min(remaining, 10*time.Second)
		if token != nil && sh.cfg.ProgressEvery > 0 {
			waitFor = min(waitFor, max(sh.cfg.ProgressEvery-time.Since(lastProgress), 10*time.Millisecond))
		}
		_, decided, err := sh.cfg.Journal.WaitGate(ctx, g.ID, waitFor.Milliseconds())
		if ctx.Err() != nil {
			sh.probe("hold_end", map[string]any{"gate": g.ID, "reason": "cancelled", "held_ms": time.Since(start).Milliseconds()})
			return false
		}
		if err == nil && decided {
			sh.probe("hold_end", map[string]any{"gate": g.ID, "reason": "decided", "held_ms": time.Since(start).Milliseconds()})
			return true
		}
		if err != nil {
			sleep(ctx, 250*time.Millisecond)
		}
		if token != nil && sh.cfg.ProgressEvery > 0 && time.Since(lastProgress) >= sh.cfg.ProgressEvery {
			progress++
			lastProgress = time.Now()
			sh.toAgent(progressLine(token, progress, g.ID))
		}
	}
}

// begin calls calls:begin, retrying a server that does not answer for ServerRetry. The
// same client_call_id makes a retry safe.
func (sh *shim) begin(ctx context.Context, runID string, req journal.BeginRequest) (journal.BeginResponse, error) {
	deadline := time.Now().Add(sh.cfg.ServerRetry)
	for {
		resp, err := sh.cfg.Journal.Begin(ctx, runID, req)
		var se *journal.StatusError
		if err == nil || (errors.As(err, &se) && se.Status < 500) || time.Now().After(deadline) || ctx.Err() != nil {
			return resp, err
		}
		sleep(ctx, 200*time.Millisecond)
	}
}

// complete records a result, retrying for 2 minutes. If that fails the step stays
// running and goes in doubt: it never runs again by itself.
func (sh *shim) complete(runID string, seq int64, req journal.CompleteRequest) {
	deadline := time.Now().Add(2 * time.Minute)
	for {
		err := sh.cfg.Journal.Complete(context.Background(), runID, seq, req)
		var se *journal.StatusError
		if err == nil || (errors.As(err, &se) && se.Status < 500) || time.Now().After(deadline) {
			if err != nil {
				slog.Warn("shim_complete_failed", "run", runID, "seq", seq, "err", err)
			}
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// run returns the shim's run, creating it on first use.
func (sh *shim) run(ctx context.Context) (string, error) {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.runID == "" && sh.cfg.RunID != "" {
		sh.runID = sh.cfg.RunID
		sh.probe("run", map[string]any{"run_id": sh.runID, "bound": true})
	}
	if sh.runID != "" {
		return sh.runID, nil
	}
	deadline := time.Now().Add(sh.cfg.ServerRetry)
	for {
		run, err := sh.cfg.Journal.CreateRun(ctx, journal.CreateRunRequest{Name: sh.cfg.Name})
		if err == nil {
			sh.runID = run.ID
			sh.probe("run", map[string]any{"run_id": run.ID})
			return run.ID, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return "", err
		}
		sleep(ctx, 200*time.Millisecond)
	}
}

// attachLoop keeps the executor attached, so the server knows when the shim dies.
func (sh *shim) attachLoop(ctx context.Context) {
	for ctx.Err() == nil {
		_ = sh.cfg.Journal.Attach(ctx, sh.executorID, nil)
		sleep(ctx, 200*time.Millisecond)
	}
}

// undoLoop runs compensations for this server once the child has answered once.
func (sh *shim) undoLoop(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-sh.ready:
	}
	for ctx.Err() == nil {
		w, err := sh.cfg.Journal.Poll(ctx, journal.PollRequest{ExecutorID: sh.executorID, Servers: []string{sh.cfg.Name}, WaitMS: 20_000})
		if err != nil {
			sleep(ctx, 500*time.Millisecond)
			continue
		}
		if w != nil {
			sh.runUndo(w)
		}
	}
}

// runUndo sends a compensation upstream with its idempotency key in _meta.
func (sh *shim) runUndo(w *journal.Work) {
	id, err := json.Marshal(fmt.Sprintf("continua-undo-%s-%d-%d", sh.executorID, w.Seq, w.Attempt))
	if err != nil {
		return
	}
	line, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": json.RawMessage(id), "method": "tools/call",
		"params": map[string]any{
			"name": w.Tool, "arguments": w.Args,
			"_meta": map[string]any{"continua/idempotency_key": w.IdempotencyKey},
		},
	})
	if err != nil {
		return
	}
	sh.probe("undo", map[string]any{"run_id": w.RunID, "seq": w.Seq, "key": w.IdempotencyKey, "attempt": w.Attempt})
	out := sh.upstream(append(line, '\n'), idKey(id))
	sh.crash("undo_after_upstream")
	result, isError := toolResult(out)
	sh.complete(w.RunID, w.Seq, journal.CompleteRequest{ClientCallID: w.ClientCallID, Result: result, IsError: isError})
}

// upstream sends line to the child and returns its response line.
func (sh *shim) upstream(line []byte, key string) []byte {
	ch := make(chan []byte, 1)
	sh.mu.Lock()
	sh.pending[key] = ch
	sh.mu.Unlock()
	sh.toChild(line)
	return <-ch
}

func (sh *shim) takePending(key string) chan []byte {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	ch := sh.pending[key]
	delete(sh.pending, key)
	return ch
}

func (sh *shim) setHold(key string, cancel context.CancelFunc) {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	sh.holds[key] = cancel
}

// cancelHold cancels the hold of a call that has not gone upstream. It reports whether
// there was one.
func (sh *shim) cancelHold(key string) bool {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	cancel, ok := sh.holds[key]
	if ok {
		delete(sh.holds, key)
		cancel()
	}
	return ok
}

func (sh *shim) dropHold(key string) {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	delete(sh.holds, key)
}

func (sh *shim) toAgent(line []byte) {
	sh.outMu.Lock()
	defer sh.outMu.Unlock()
	_, _ = sh.cfg.Stdout.Write(line)
}

func (sh *shim) toChild(line []byte) {
	sh.inMu.Lock()
	defer sh.inMu.Unlock()
	_, _ = sh.childIn.Write(line)
}

func (sh *shim) replyError(id json.RawMessage, text string) {
	result, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": true})
	sh.toAgent(resultLine(id, result))
}

func (sh *shim) crash(point string) {
	if sh.cfg.Crash == point {
		sh.probe("crash", map[string]any{"point": point})
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		select {}
	}
}

func (sh *shim) probe(event string, fields map[string]any) {
	if sh.cfg.ProbePath == "" {
		return
	}
	rec := map[string]any{"event": event, "t_ms": time.Since(sh.start).Milliseconds(), "server": sh.cfg.Name}
	for k, v := range fields {
		rec[k] = v
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return
	}
	sh.probeMu.Lock()
	defer sh.probeMu.Unlock()
	f, err := os.OpenFile(sh.cfg.ProbePath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
}

// parse reads the routing fields of one JSON-RPC message. A batch or a line that is not
// a JSON object passes through unparsed.
func parse(line []byte) (rpc, bool) {
	var msg rpc
	trimmed := strings.TrimSpace(string(line))
	if !strings.HasPrefix(trimmed, "{") || json.Unmarshal([]byte(trimmed), &msg) != nil {
		return rpc{}, false
	}
	return msg, true
}

func idKey(id json.RawMessage) string { return strings.TrimSpace(string(id)) }

// toolResult reads the CallToolResult of a response line. A JSON-RPC error becomes an
// error result.
func toolResult(line []byte) (json.RawMessage, bool) {
	var resp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(line, &resp); err != nil || resp.Error != nil || len(resp.Result) == 0 {
		text := "the MCP server's response could not be read"
		if resp.Error != nil {
			text = fmt.Sprintf("MCP error %d: %s", resp.Error.Code, resp.Error.Message)
		}
		result, _ := json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": true})
		return result, true
	}
	var r struct {
		IsError bool `json:"isError"`
	}
	_ = json.Unmarshal(resp.Result, &r)
	return resp.Result, r.IsError
}

func resultLine(id, result json.RawMessage) []byte {
	return []byte(`{"jsonrpc":"2.0","id":` + string(id) + `,"result":` + string(result) + "}\n")
}

func progressLine(token json.RawMessage, n int, gateID string) []byte {
	line, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "method": "notifications/progress",
		"params": map[string]any{
			"progressToken": token, "progress": n,
			"message": "Waiting for approval in Continua (gate " + gateID + ")",
		},
	})
	return append(line, '\n')
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
