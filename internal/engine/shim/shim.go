// Package shim has the client side of engine v2: the MCP stdio shim (#150), `continua mcp
// wrap`, and `continua run` (#584), which starts an agent in one run.
//
// Shim. An agent starts it in place of an MCP server, and it starts the server, or connects
// to it over Streamable HTTP. It journals each tools/call before the call goes to the server
// (the upstream), and records the result.
//
// Both commands are HTTP clients of the continua server and never open the SQLite file.
//
// Front (#585). The server itself serves MCP over Streamable HTTP at /mcp/{server}, in
// front of an HTTP upstream (see Front). Each of its sessions is a shim in the server
// process: the same code, with an HTTP client in place of stdin and stdout, and requests to
// the API router of the server in place of a connection.
//
// Pass-through. Each message goes on as the bytes that came, in both directions. Only the
// tools/call requests wait, for the answer of continua, and their responses wait until
// continua has them. The calls go upstream in the order of the agent, but the calls after one
// that waits for a decision do not wait with it. Other messages do not wait for calls. The shim
// writes a message of its own only where the upstream gives none: for a call that does not run,
// whose result is recorded already, or whose answer is lost, and the progress or the task of a
// call that waits for a decision. For its tasks it adds the extension to the answer to a
// server/discover, and takes its handles out of a subscriptions/listen. It also answers a line of the agent that is not JSON, and does not pass it on: the
// upstream may read more than JSON, and the line can have a tools/call.
//
// Exactly once. A call goes upstream once, after continua answered execute, and nothing
// sends it again: when continua is away at the end of a call, the agent gets the result
// and the shim sends it to continua until continua has it. A call that the shim did not
// send is abandoned. When the upstream dies, or a connection breaks, before the answer, the
// call may have run: it completes with an unknown outcome and becomes in_doubt.
//
// When the answer of continua to a begin is lost, the call does not go upstream. Continua
// can have answered with the recorded result of an earlier pass, so the next identical call
// repeats that begin, with its client_call_id, and gets that answer. After the end of the
// session the shim withdraws the call (client.withdraw): continua abandons the step of the
// answer, or gives its recorded result back to the pass, and answers that begin no more.
//
// The agent. A pass is one life of the agent process (findAgent), and each MCP session of it
// has a shim. So what one session got is used up for the others: when the agent does not get
// an answer, because it cancelled the call or its session ended, the shim tells continua, and
// the next equal call of any session gets that result. The shim tells continua at once, also
// while the session goes on, and the next equal call of the session waits until continua has
// the result back: before, continua counts it as used up, and the call would run again. The
// shim also tells continua that the agent got a recorded result. Until continua knows one or
// the other, an equal write of another session waits (calls.ErrAnswerUnread). It waits in the
// same way for a call that the agent cancelled while it runs: the shim says so at once
// (awaitLate).
//
// The end of the agent. The shim ends its attachment as soon as the agent is gone, as its
// own death does, and sends no more calls upstream. The server marks the calls in flight
// in_doubt, so the shim of the next agent, on the same run, does not repeat them. The shim
// waits for their results and records them, which settles them, and withdraws the calls whose
// begin has no answer. It waits up to drainTimeout for continua. After a signal it waits for
// about a second, and it ends the upstream before it ends itself.
//
// Decisions. A call that waits on a gate is held until somebody decides, for a time that continua
// gives, and the hold goes on while continua restarts (awaitGate). After that the shim withdraws
// the call and tells the agent to repeat it. The gate stays, and the next equal call takes it over.
//
// An agent that takes the tasks of MCP gets a handle at once, and polls for the result (tasks.go).
//
// Runs. Continua finds the run of each call (calls.Resolve): the trace context of the call
// comes first, then the run of `continua run`, then the connection.
//
// Equal calls at the same time. A client can stop to wait for a call and not say so, and its
// model makes the call again. So a call that comes before an equal one of the session has its
// answer does not go upstream (awaitEqual).
//
// Fail closed. Without continua, a tools/call gets an error that says what to do. With
// FailOpen it goes upstream, and the journal does not have it, but only when no connection to
// continua was made. Each answer, and each begin that continua can have, fails closed: the
// journal can have the call already.
package shim

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
)

const (
	// defaultBeginWait is how long a call waits for the answer of continua to its begin. A
	// restart of continua fits in it.
	defaultBeginWait = 5 * time.Second
	// answerWait is how long an answer waits until continua has it. The agent gets it then,
	// and the shim goes on to record it.
	answerWait = 3 * time.Second
	// drainTimeout is how long the calls in flight have to end, and continua to record
	// them, after the agent ended.
	drainTimeout = 30 * time.Second
)

// RunIDVariable gives an agent, and the shims that it starts, their run.
const RunIDVariable = "CONTINUA_RUN_ID"

// Continua is how to reach the continua server.
type Continua struct {
	Endpoint, Project, AuthToken string
	// Transport sends the requests, in place of a connection to Endpoint. The HTTP front
	// sends them to the server that it is a part of.
	Transport http.RoundTripper
}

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
	// FailOpen sends a call upstream when continua is not there to record it.
	FailOpen bool
	// Continua is the server that records the calls.
	Continua
	// BeginWait is how long a call waits until continua has its begin. 0 is 5 seconds.
	BeginWait time.Duration
	// RunID is the run of each call whose trace context names no other one. Without it
	// continua finds the run of each call, or makes one for the shim.
	RunID *uuid.UUID
	// Stdin and Stdout are the connection to the agent.
	Stdin  io.Reader
	Stdout io.WriteCloser
	// Stderr is the standard error of the shim, which also gets that of a stdio upstream.
	Stderr *os.File
}

// upstream is the MCP server behind the shim.
type upstream interface {
	// send sends one message. With an error, sent is false when the message did not arrive
	// for sure. An upstream can also fail a request later, with shim.failed.
	send(m *message) (sent bool, err error)
	// ended is closed when the upstream can answer no request any more.
	ended() <-chan struct{}
	// close ends the upstream and returns the exit code of the shim.
	close(e *ending) int
}

// agent is the connection to the agent: its standard input and output, or the HTTP front.
type agent interface {
	// write sends one message to the agent: an answer of the shim, or one of the upstream.
	write(line []byte)
	// relay sends a message of the upstream that came with the response to the request with
	// the idKey related, or with no response for "".
	relay(line []byte, related string)
	// answer sends the answer to a tools/call. It calls end once, with lost true when the
	// agent did not get it as far as the shim can tell: the HTTP front saw its client leave
	// first. Until then the next equal call of the pass waits.
	answer(line []byte, end func(lost bool))
	// waitForRoom holds back a fast upstream while the agent has a lot to read.
	waitForRoom()
	// close returns when the agent has read every message, or ctx ends. No message goes to
	// the agent after it.
	close(ctx context.Context)
}

// ending has the signals that end the shim before its time.
type ending struct {
	// signalled ends at the first one, and killed at the second one.
	signalled, killed context.Context
}

// within returns a context that ends after the time normal. After the first signal it has
// only the time hurried left, and after the second one none.
func (e *ending) within(normal, hurried time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(e.killed, normal)
	unhook := context.AfterFunc(e.signalled, func() {
		sleep(ctx, hurried)
		cancel()
	})
	return ctx, func() {
		unhook()
		cancel()
	}
}

type shim struct {
	cfg      *Config
	log      *logger
	client   *client
	link     *link
	agent    agent
	upstream upstream
	catalog  *catalog
	// executorID is unique to this process, and passID to the life of the agent, which can
	// have more shims.
	executorID, passID string
	// ctx ends with the shim, and attached when the agent is gone, which ends the
	// attachment.
	ctx, attached context.Context
	detach, stop  context.CancelFunc
	beginWait     time.Duration
	// linked ends when the link to continua does.
	linked sync.WaitGroup

	// answers counts the calls without an answer, records what continua does not have of
	// them, and uploads the catalogs that it does not have.
	answers, records, uploads *tracker

	mu sync.Mutex
	// inFlight has the calls that the agent made, by idKey, until they have an answer.
	inFlight map[string]*call
	// ending has the calls whose end is there, by idKey, until the agent got it.
	ending map[string]*call
	// unanswered has the first of the equal calls without an answer, by the run that its baggage
	// names and its call key. A call can get another key when its turn comes (place).
	unanswered map[callInRun]*call
	// turn is closed when the last call that the agent made has gone upstream, or has not.
	turn chan struct{}
	// lateAt is when a call last failed without an answer to its begin. Only the call whose
	// turn it is uses it.
	lateAt time.Time

	passes *passes
	undos  *undos
	tasks  *tasks
}

// Run is the shim, from the start of the upstream to the end of the agent or of the
// upstream. It returns the exit code of the process.
//
// After the end of the agent, the calls in flight still get their results. An agent that
// does not wait for that sends signals, and kills the shim in the end. The upstream must not
// stay behind then, so it ends in less than two seconds after signalled ends, and at once
// when killed ends.
func Run(signalled, killed context.Context, cfg *Config) (exitCode int, err error) {
	log := newLogger(cfg.Stderr, "continua mcp wrap: ")
	defer log.close()
	executor, passID, err := newExecutor(cfg)
	if err != nil {
		return 0, err
	}
	s := newShim(cfg, log, executor, passID)
	if cfg.URL != "" {
		s.upstream = newRemote(s, cfg.URL, cfg.Header)
	} else if s.upstream, err = startChild(cfg.Argv, "", cfg.Stderr, s.fromUpstream, s.upstreamEnded); err != nil {
		s.stop()
		return 0, fmt.Errorf("start the MCP server %s: %w", cfg.Server, err)
	}
	output := newAgentOutput(cfg.Stdout, s.detach)
	s.agent = output
	go output.run()
	s.startLink()
	defer s.linked.Wait()
	defer s.stop()

	go func() {
		defer s.detach()
		readLines(cfg.Stdin, func(line []byte) {
			if line[len(line)-1] != '\n' {
				line = append(line, '\n') // the end of the input ended the message
			}
			s.fromAgent(line)
		})
	}()
	defer context.AfterFunc(signalled, s.detach)()
	select {
	case <-s.attached.Done():
	case <-s.upstream.ended():
	}
	return s.drain(&ending{signalled, killed}), nil
}

// drain ends the shim after the end of the agent, or of the upstream: the calls in flight
// get their results, the upstream ends, and continua gets the records. It returns the exit
// code of the upstream.
func (s *shim) drain(end *ending) (exitCode int) {
	results, cancel := end.within(drainTimeout, 800*time.Millisecond)
	defer cancel()
	s.answers.wait(results.Done())
	exitCode = s.upstream.close(end)
	// The end of the upstream ended the calls that were left.
	rest, cancel := end.within(drainTimeout, 400*time.Millisecond)
	defer cancel()
	s.answers.wait(rest.Done())
	s.agent.close(rest)
	s.records.wait(rest.Done())
	uploads, cancel := end.within(2*time.Second, 0)
	defer cancel()
	s.uploads.wait(uploads.Done())
	// What continua does not have by now, it does not get. The log says so.
	s.stop()
	last, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	s.records.wait(last.Done())
	s.uploads.wait(last.Done())
	s.linked.Wait()
	return exitCode
}

// newShim returns a shim without its upstream and its agent, which the caller sets.
func newShim(cfg *Config, log *logger, executor *contract.ExecutorRegisterRequest, passID string) *shim {
	c := newClient(&cfg.Continua)
	beginWait := cfg.BeginWait
	if beginWait == 0 {
		beginWait = defaultBeginWait
	}
	first := make(chan struct{})
	close(first)
	ctx, stop := context.WithCancel(context.Background())
	attached, detach := context.WithCancel(ctx)
	return &shim{
		cfg: cfg, log: log, client: c, link: newLink(c, log, cfg.FailOpen, beginWait, executor),
		attached: attached, detach: detach, stop: stop, beginWait: beginWait,
		catalog: newCatalog(), executorID: executor.ExecutorId, passID: passID, ctx: ctx, answers: newTracker(), records: newTracker(), uploads: newTracker(),
		inFlight: map[string]*call{}, ending: map[string]*call{}, unanswered: map[callInRun]*call{}, turn: first, passes: newPasses(), undos: newUndos(), tasks: newTasks(),
	}
}

// startLink keeps the shim attached until the agent is gone, and runs compensations while it is.
func (s *shim) startLink() {
	s.linked.Go(func() { s.link.run(s.attached) })
	s.linked.Go(s.runUndos)
}

// newExecutor is what continua learns about the shim: what its upstream is, for a user and
// for the undo of a call (describeUpstream), and no value of the environment. A command or a
// URL can hold a secret.
//
// Of the processes that started the shim, continua gets only the pids and the start times.
// They bind a shim without a run id to the run of `continua run`: many agents do not pass
// CONTINUA_RUN_ID to the servers that they start. One of them, the agent, names the pass of
// the calls, and the capture group of the runs (findAgent).
func newExecutor(cfg *Config) (executor *contract.ExecutorRegisterRequest, passID string, err error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, "", fmt.Errorf("find the working directory: %w", err)
	}
	executor = &contract.ExecutorRegisterRequest{
		ExecutorId: uuid.NewString(), Kind: contract.ExecutorKindShim, Server: &cfg.Server, Cwd: cwd,
		PidChain: ancestors(os.Getpid()), RunId: cfg.RunID,
	}
	passID, group := findAgent(os.Getpid(), executor.PidChain, executor.ExecutorId)
	executor.CaptureGroup = &group
	if cfg.RunID != nil {
		executor.PidChain = []contract.ProcessIdentity{} // it has its run
	}
	if err := describeUpstream(executor, cfg); err != nil {
		return nil, "", err
	}
	return executor, passID, nil
}

// describeUpstream sets what continua learns about the upstream: the parts of its command
// that shownArgs shows, or the scheme and the host of its URL, and the hash of the exact
// upstream to compare it by.
func describeUpstream(executor *contract.ExecutorRegisterRequest, cfg *Config) error {
	exact := cfg.URL
	if cfg.URL != "" {
		upstream, err := url.Parse(cfg.URL)
		if err != nil {
			return errors.New("the URL of the MCP server is not valid") // the error has the URL
		}
		shown := upstream.Scheme + "://" + upstream.Host
		executor.UpstreamUrl = &shown
	} else {
		shown := shownArgs(cfg.Argv)
		executor.UpstreamArgv, exact = &shown, strings.Join(cfg.Argv, "\x00")
	}
	sum := sha256.Sum256([]byte(exact))
	hash := hex.EncodeToString(sum[:])
	executor.UpstreamSha256 = &hash
	return nil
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
	if len(bytes.TrimSpace(line)) == 0 {
		if s.cfg.URL == "" {
			_, _ = s.upstream.send(&message{line: line})
		}
		return
	}
	if !json.Valid(line) {
		// The upstream may read more than JSON, and the line can have a tools/call. No request
		// of the agent has the id null, so a person must be able to see the error too.
		s.log.printf("a line of the agent is not valid JSON, so it did not go to the MCP server (error %d)", codeParseError)
		s.agent.write(errorLine(json.RawMessage("null"), codeParseError,
			"This line is not valid JSON, so Continua did not pass it on."))
		return
	}
	m := parseMessage(line)
	if m.batch != nil && (s.cfg.URL != "" || hasToolsCall(m.batch)) {
		s.refuseBatch(m.batch)
		return
	}
	defer s.undos.sees(&m)
	if s.forTask(&m) {
		return
	}
	switch m.method {
	case methodToolsCall:
		s.callTool(&m)
		return
	case methodListen:
		s.tasks.listens(&m)
	case methodDiscover:
		s.tasks.asks(&m)
	case methodCancelled:
		if s.tasks.polled(m.cancelledKey()) {
			return // the upstream does not know the request
		}
		if c := s.openCall(m.cancelledKey()); c != nil {
			sent, late := c.cancelSent()
			if given := c.takenBack(); late && given != nil {
				s.crossed(c, given)
			}
			if !sent {
				return // the upstream does not know the request
			}
			if !late {
				// It stays in flight, because a result can still come. Nobody waits for it, but the
				// next equal call does.
				s.awaitLate(c)
				s.finish(c)
			}
		}
	case methodInitialize:
		s.link.identify(m.initializedBy())
	case methodToolsList:
		s.listTools(&m)
		return
	}
	s.sendUpstream(&m)
}

// sendUpstream sends a message of the agent upstream, and answers a request that did not get
// there.
func (s *shim) sendUpstream(m *message) {
	if sent, err := s.upstream.send(m); err != nil && m.isRequest() {
		s.failed(m, sent, err)
	}
}

// hasToolsCall reports whether a batch has a tools/call, or an array, which is no valid
// message and can have one in it.
func hasToolsCall(batch []message) bool {
	for i := range batch {
		if batch[i].method == methodToolsCall || batch[i].isArray() {
			return true
		}
	}
	return false
}

// refuseBatch answers each request of a batch that the shim would have to split: one with a
// tools/call, and any one for a remote upstream. MCP has no batches since 2025-06-18.
func (s *shim) refuseBatch(batch []message) {
	for i := range batch {
		id := batch[i].id
		if batch[i].isArray() {
			id = json.RawMessage("null")
		} else if !batch[i].isRequest() {
			continue
		}
		s.agent.write(errorLine(id, codeInvalidRequest,
			"Continua cannot pass this JSON-RPC batch, so it sent no part of it. Send each request on its own."))
	}
}

// fromUpstream handles one message of a stdio upstream.
func (s *shim) fromUpstream(line []byte) {
	s.fromUpstreamFor(line, "")
}

// fromUpstreamFor handles one message of the upstream that came with the response to the
// request with the idKey related, or with no response for "".
func (s *shim) fromUpstreamFor(line []byte, related string) {
	if line[len(line)-1] != '\n' {
		// The output of the upstream ended here. A part of a message is no answer.
		if !json.Valid(line) {
			s.log.printf("the MCP server %s ended in the middle of a message, which is lost", s.cfg.Server)
			return
		}
		line = append(line, '\n')
	}
	m := parseMessage(line)
	if m.isResponse() {
		if s.undos.answered(&m) {
			return
		}
		if c := s.take(idKey(m.id)); c != nil {
			s.tasks.sees(m.result)
			s.answered(c, &m)
			return
		}
		line = s.tasks.passes(&m)
		if s.catalog.answered(&m) {
			s.catalogChanged()
		}
	}
	if m.method == methodToolsChanged || m.isArray() { // a batch can have one in it
		s.catalog.changed()
	}
	s.agent.relay(line, related)
	s.agent.waitForRoom()
}

// upstreamEnded fails the calls that went to a stdio upstream that has ended.
func (s *shim) upstreamEnded() {
	s.undos.upstreamEnded()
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
