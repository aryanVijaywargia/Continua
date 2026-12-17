// Package shim is the MCP stdio shim of engine v2 (#150), `continua mcp wrap`: an agent
// starts it in place of an MCP server, and it starts the server, or connects to it over
// Streamable HTTP. It journals each tools/call before the call goes to the server (the
// upstream), and records the result. It is an HTTP client of the continua server and
// never opens the SQLite file.
//
// Pass-through. Each message goes on as the bytes that came, in both directions. Only the
// tools/call requests wait, for the answer of continua, and their responses wait until
// continua has them. The calls go upstream in the order of the agent, and other messages
// do not wait for them. The shim writes a message of its own only where the upstream gives
// none: for a call that does not run, whose result is recorded already, or whose answer is
// lost.
//
// Exactly once. A call goes upstream once, after continua answered execute, and nothing
// sends it again: when continua is away at the end of a call, the agent gets the result
// and the shim sends it to continua until continua has it. A call that the shim did not
// send is abandoned. When the upstream dies, or a connection breaks, before the answer, the
// call may have run: it completes with an unknown outcome and becomes in_doubt.
//
// The end of the agent. The shim ends its attachment as soon as the agent is gone, as its
// own death does, and sends no more calls upstream. The server marks the calls in flight
// in_doubt, so the shim of the next agent, on the same run, does not repeat them. The shim
// waits for their results and records them, which settles them.
//
// Fail closed. Without continua, a tools/call gets an error that says what to do. With
// FailOpen it goes upstream, and the journal does not have it.
package shim

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	contract "github.com/continua-ai/continua/contracts/generated/go"
	"github.com/continua-ai/continua/internal/ai/redact"
)

const (
	// beginWait is how long a call waits for a continua that is away. A restart fits in it.
	beginWait = 5 * time.Second
	// answerWait is how long an answer waits until continua has it. The agent gets it then,
	// and the shim goes on to record it.
	answerWait = 3 * time.Second
	// drainTimeout is how long the calls in flight have to end, and continua to record
	// them, after the agent ended.
	drainTimeout = 30 * time.Second
)

// Config is how the shim runs.
type Config struct {
	// Server is the name of the MCP server in the journal.
	Server string
	// Argv is the command of a stdio upstream. It gets the environment of the shim.
	Argv []string
	// URL is the address of a Streamable HTTP upstream, in place of Argv, and Header what
	// the shim sends to it with each request.
	URL    string
	Header http.Header
	// FailOpen sends a call upstream when continua cannot record it.
	FailOpen bool
	// Endpoint, Project and AuthToken are the settings of the continua server.
	Endpoint  string
	Project   string
	AuthToken string
	// RunID is the run of every call. Without it continua finds the run of each call, or
	// makes one for the shim.
	RunID *uuid.UUID
	// Stdin and Stdout are the connection to the agent.
	Stdin  io.Reader
	Stdout io.WriteCloser
	// Stderr is the standard error of the shim and of a stdio upstream. It is a file, so
	// the upstream writes to it itself.
	Stderr *os.File
}

// upstream is the MCP server behind the shim.
type upstream interface {
	// send sends one message. With an error, sent is false when the message did not arrive
	// for sure. An upstream can also fail a request later, with shim.failed.
	send(m *message) (sent bool, err error)
	// ended is closed when the upstream can answer no request any more.
	ended() <-chan struct{}
	// close ends the upstream and returns the exit code of the shim. When ctx ends, it
	// hurries.
	close(ctx context.Context) int
}

type shim struct {
	cfg      *Config
	log      *logger
	client   *client
	link     *link
	agent    *agentOutput
	upstream upstream
	catalog  *catalog
	// executorID is unique to this process, which is one pass over its runs.
	executorID string
	// ctx ends with the shim, and attached when the agent is gone, which ends the
	// attachment.
	ctx, attached context.Context
	detach        context.CancelFunc

	// answers counts the calls without an answer, and records what continua does not have.
	answers, records *tracker

	mu sync.Mutex
	// inFlight has the calls that the agent made, by idKey, until they have an answer.
	inFlight map[string]*call
	// turn is closed when the last call that the agent made has gone upstream, or has not.
	turn chan struct{}

	passes *passes
}

// Run is the shim, from the start of the upstream to the end of the agent or of the
// upstream. It returns the exit code of the process. When ctx ends, the calls in flight
// still get their results, as when the agent ends.
func Run(ctx context.Context, cfg *Config) (exitCode int, err error) {
	log := newLogger(cfg.Stderr)
	defer log.close()
	executor, err := newExecutor(cfg)
	if err != nil {
		return 0, err
	}
	background, stop := context.WithCancel(context.Background())
	s := newShim(background, cfg, log, executor)
	if cfg.URL != "" {
		s.upstream = newRemote(s, cfg.URL, cfg.Header)
	} else if s.upstream, err = startChild(cfg.Argv, cfg.Stderr, s.fromUpstream, s.upstreamEnded); err != nil {
		stop()
		return 0, fmt.Errorf("start the MCP server %s: %w", cfg.Server, err)
	}
	var linked sync.WaitGroup
	linked.Go(func() { s.link.run(s.attached) })
	defer linked.Wait()
	defer stop()

	go func() {
		defer s.detach()
		readLines(cfg.Stdin, func(line []byte) {
			if line[len(line)-1] != '\n' {
				line = append(line, '\n') // the end of the input ended the message
			}
			s.fromAgent(line)
		})
	}()
	defer context.AfterFunc(ctx, s.detach)()
	select {
	case <-s.attached.Done():
	case <-s.upstream.ended():
	}

	drain, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()
	s.answers.wait(drain.Done())
	exitCode = s.upstream.close(ctx)
	// The end of the upstream ended the calls that were left.
	s.answers.wait(drain.Done())
	_ = cfg.Stdout.Close()
	s.records.wait(drain.Done())
	// What continua does not have by now, it does not get. The log says so.
	stop()
	ended, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	s.records.wait(ended.Done())
	return exitCode, nil
}

func newShim(ctx context.Context, cfg *Config, log *logger, executor *contract.ExecutorRegisterRequest) *shim {
	c := newClient(cfg)
	first := make(chan struct{})
	close(first)
	attached, detach := context.WithCancel(ctx)
	return &shim{
		cfg: cfg, log: log, client: c, link: newLink(c, log, cfg.FailOpen, executor), agent: newAgentOutput(cfg.Stdout, detach),
		attached: attached, detach: detach,
		catalog: newCatalog(), executorID: executor.ExecutorId, ctx: ctx, answers: newTracker(), records: newTracker(),
		inFlight: map[string]*call{}, turn: first, passes: newPasses(),
	}
}

// newExecutor is what continua learns about the shim: what its upstream is, for a user and
// for the undo of a call, and no value of the environment. A command or a URL can hold a
// secret. Continua gets a placeholder for each argument that looks like one, only the
// scheme and the host of a URL, and the hash of the exact upstream to compare it by.
//
// The process chain, which binds a shim to the run of `continua run`, comes with #584.
func newExecutor(cfg *Config) (*contract.ExecutorRegisterRequest, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("find the working directory: %w", err)
	}
	executor := &contract.ExecutorRegisterRequest{
		ExecutorId: uuid.NewString(), Kind: contract.ExecutorKindShim, Server: &cfg.Server, Cwd: cwd,
		PidChain: []contract.ProcessIdentity{}, RunId: cfg.RunID,
	}
	exact := cfg.URL
	if cfg.URL != "" {
		upstream, err := url.Parse(cfg.URL)
		if err != nil {
			return nil, errors.New("the URL of the MCP server is not valid") // the error has the URL
		}
		shown := upstream.Scheme + "://" + upstream.Host
		executor.UpstreamUrl = &shown
	} else {
		shown := redact.New().RedactArgs(cfg.Argv)
		executor.UpstreamArgv, exact = &shown, strings.Join(cfg.Argv, "\x00")
	}
	sum := sha256.Sum256([]byte(exact))
	hash := hex.EncodeToString(sum[:])
	executor.UpstreamSha256 = &hash
	return executor, nil
}

// readLines calls handle for each line of r, with its newline, until r ends. A line can
// have any length.
func readLines(r io.Reader, handle func(line []byte)) {
	lines := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := lines.ReadBytes('\n')
		if len(line) > 0 {
			handle(line)
		}
		if err != nil {
			return
		}
	}
}

// fromAgent handles one message of the agent.
func (s *shim) fromAgent(line []byte) {
	m := parseMessage(line)
	if m.batch != nil && (s.cfg.URL != "" || hasToolsCall(m.batch)) {
		s.refuseBatch(m.batch)
		return
	}
	switch m.method {
	case methodToolsCall:
		s.callTool(&m)
		return
	case methodCancelled:
		if c := s.inFlightCall(m.cancelledKey()); c != nil {
			if !c.cancelSent() {
				return // the upstream does not know the request
			}
			// It stays in flight, because a result can still come. Nobody waits for it: without
			// one, the step is in doubt when the shim ends.
			s.finish(c)
		}
	case methodInitialize:
		s.link.identify(m.initializedBy())
	case methodToolsList:
		s.catalog.asked(&m)
	}
	if sent, err := s.upstream.send(&m); err != nil && m.isRequest() {
		s.failed(&m, sent, err)
	}
}

func hasToolsCall(batch []message) bool {
	for i := range batch {
		if batch[i].method == methodToolsCall {
			return true
		}
	}
	return false
}

// refuseBatch answers each request of a batch that the shim would have to split: one with a
// tools/call, and any one for a remote upstream. MCP has no batches since 2025-06-18.
func (s *shim) refuseBatch(batch []message) {
	for i := range batch {
		if batch[i].isRequest() {
			s.agent.write(errorLine(batch[i].id, codeInvalidRequest,
				"Continua cannot pass this JSON-RPC batch, so it sent no part of it. Send each request on its own."))
		}
	}
}

// fromUpstream handles one message of the upstream.
func (s *shim) fromUpstream(line []byte) {
	m := parseMessage(line)
	if m.isResponse() {
		if c := s.take(idKey(m.id)); c != nil {
			s.answered(c, &m)
			return
		}
		if s.catalog.answered(&m) {
			s.catalogChanged()
		}
	}
	s.agent.write(line)
}

// upstreamEnded fails the calls that went to a stdio upstream that has ended.
func (s *shim) upstreamEnded() {
	s.mu.Lock()
	calls := make([]*call, 0, len(s.inFlight))
	for _, c := range s.inFlight {
		calls = append(calls, c)
	}
	s.mu.Unlock()
	for _, c := range calls {
		c.mu.Lock()
		sent := c.sent
		c.mu.Unlock()
		if sent {
			s.failed(&c.message, true, errUpstreamEnded)
		}
	}
}

var errUpstreamEnded = errors.New("the MCP server ended")
