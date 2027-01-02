package shim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
)

const (
	// startTimeout is how long an MCP server can take to start. A launcher such as npx can
	// download it first.
	startTimeout = 3 * time.Minute
	// sessionVersion is the version of MCP that a Compensator asks for first.
	sessionVersion = "2025-11-25"
	// codeMethodNotFound is the JSON-RPC error for a question of an MCP server that a
	// Compensator does not answer.
	codeMethodNotFound = -32601
)

// Compensator is an MCP server that `continua engine undo` runs for the compensations of a plan
// (#603), when no shim of an agent has it. It is a shim whose agent only opens the connection.
type Compensator struct {
	shim *shim

	mu sync.Mutex
	// answers has the requests that wait for their response, by idKey.
	answers map[string]chan message
	next    int
}

// StartCompensator starts the MCP server of cfg in the directory cwd, opens the connection to it,
// and runs the compensations that continua has for this server and directory until Close. version
// is the one of Continua, for the MCP server.
func StartCompensator(ctx context.Context, cfg *Config, cwd, version string) (*Compensator, error) {
	executor := &contract.ExecutorRegisterRequest{
		ExecutorId: uuid.NewString(), Kind: contract.ExecutorKindCli, Server: &cfg.Server, Cwd: cwd,
		PidChain: []contract.ProcessIdentity{},
	}
	if err := describeUpstream(executor, cfg); err != nil {
		return nil, err
	}
	s := newShim(cfg, newLogger(cfg.Stderr, "continua engine undo: "), executor, executor.ExecutorId)
	c := &Compensator{shim: s, answers: map[string]chan message{}}
	s.agent = c
	if cfg.URL != "" {
		s.upstream = newRemote(s, cfg.URL, cfg.Header)
	} else {
		child, err := startChild(cfg.Argv, cwd, cfg.Stderr, s.fromUpstream, s.upstreamEnded)
		if err != nil {
			s.stop()
			s.log.close()
			return nil, fmt.Errorf("start the MCP server %s: %w", cfg.Server, err)
		}
		s.upstream = child
	}
	opening, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	if err := c.open(opening, version); err != nil {
		c.Close(ctx)
		return nil, fmt.Errorf("connect to the MCP server %s: %w", cfg.Server, err)
	}
	s.startLink()
	return c, nil
}

// Ended is closed when the MCP server has ended. It is nil for one at a URL.
func (c *Compensator) Ended() <-chan struct{} { return c.shim.upstream.ended() }

// Close waits until the compensation in flight has its result and continua has that, and ends the
// MCP server. It does so at once when ctx ends.
func (c *Compensator) Close(ctx context.Context) {
	c.shim.detach()
	c.shim.drain(&ending{signalled: ctx, killed: ctx})
	c.shim.log.close()
}

// open opens the connection as an MCP client does. A server that knows only versions without
// sessions refuses initialize. Then the client lists the tools, because a remote server wants
// some arguments of a call repeated in headers, as the schema of the tool says.
func (c *Compensator) open(ctx context.Context, version string) error {
	client := map[string]any{"name": "continua", "version": version}
	_, refused := c.request(ctx, methodInitialize, map[string]any{
		"protocolVersion": sessionVersion, "capabilities": struct{}{}, "clientInfo": client,
	})
	if refused == nil {
		c.shim.fromAgent(encodeLine(&response{JSONRPC: "2.0", Method: methodInitialized}))
		return nil
	}
	metadata := map[string]any{
		"io.modelcontextprotocol/protocolVersion": sessionlessVersion, "io.modelcontextprotocol/clientInfo": client,
		"io.modelcontextprotocol/clientCapabilities": struct{}{},
	}
	for cursor := ""; ; {
		params := map[string]any{"_meta": metadata}
		if cursor != "" {
			params["cursor"] = cursor
		}
		answer, err := c.request(ctx, methodToolsList, params)
		if err != nil {
			return refused // a server with sessions is likely, and this error says more about it
		}
		var page struct {
			NextCursor string `json:"nextCursor"`
		}
		_ = json.Unmarshal(answer, &page)
		if cursor = page.NextCursor; cursor == "" {
			return nil
		}
	}
}

// request sends one request and returns its result.
func (c *Compensator) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	encoded, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	answered := make(chan message, 1)
	c.mu.Lock()
	c.next++
	id := fmt.Appendf(nil, `"continua-%d"`, c.next)
	c.answers[idKey(id)] = answered
	c.mu.Unlock()
	c.shim.fromAgent(encodeLine(&response{JSONRPC: "2.0", ID: id, Method: method, Params: encoded}))
	select {
	case m := <-answered:
		if m.result == nil {
			return nil, errors.New(errorText(m.rpcError))
		}
		return m.result, nil
	case <-c.Ended():
		return nil, errUpstreamEnded
	case <-ctx.Done():
		return nil, errors.New("it did not answer")
	}
}

// write gets each message of the MCP server.
func (c *Compensator) write(line []byte) {
	m := parseMessage(line)
	switch {
	case m.isResponse():
		c.mu.Lock()
		answered := c.answers[idKey(m.id)]
		delete(c.answers, idKey(m.id))
		c.mu.Unlock()
		if answered != nil {
			answered <- m
		}
	case m.isRequest():
		answer := errorLine(m.id, codeMethodNotFound, "This client answers no "+m.method+".")
		if m.method == "ping" {
			answer = resultLine(m.id, json.RawMessage(`{}`))
		}
		go c.shim.fromAgent(answer) // the MCP server may read it only after more output
	}
}

func (c *Compensator) relay(line []byte, _ string)        { c.write(line) }
func (c *Compensator) answer(line []byte, end func(bool)) { c.write(line); end(false) }
func (*Compensator) waitForRoom()                         {}
func (*Compensator) close(context.Context)                {}
