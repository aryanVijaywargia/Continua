package shim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
)

const (
	// requestTimeout bounds one request to continua. A begin has less time.
	requestTimeout = 30 * time.Second
	// dialTimeout is less than the time that a call waits, so the call still learns that
	// nobody listens.
	dialTimeout = 2 * time.Second
	// maxRequestBytes is the largest request that continua reads. It can close the
	// connection on a larger one before the shim has read the answer.
	maxRequestBytes = 64 << 20
	// attachTimeout is how long the attach stream can be silent: continua writes a newline
	// to it every 10 seconds.
	attachTimeout = 45 * time.Second
	// maxRetryDelay is under the start grace of continua (3 seconds), in which an executor
	// has to attach again.
	maxRetryDelay = time.Second
	// refusedDelay is the time between attempts to register with a server that refuses the
	// executor, for example because it has no engine.
	refusedDelay = 5 * time.Second
)

// retryDelay is the time before the next attempt after n attempts that failed.
func retryDelay(n int) time.Duration {
	return min(50*time.Millisecond<<min(n, 10), maxRetryDelay)
}

// sleep returns false when ctx ends first.
func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// apiError is an error that continua answered.
type apiError struct {
	status  int
	code    string
	message string
	// run is the run that the call belongs to, for the code run_changed, and ignoreArgs the paths that
	// the run leaves out of its key. A continua from before #753 leaves out none.
	run        uuid.UUID
	ignoreArgs []string
}

func (e *apiError) Error() string { return e.message }

// runChanged returns the run of a call that was counted for another one, or by another key, and the
// paths that its key leaves out there.
func runChanged(err error) (run uuid.UUID, ignoreArgs []string, changed bool) {
	var answered *apiError
	if errors.As(err, &answered) {
		run, ignoreArgs = answered.run, answered.ignoreArgs
	}
	return run, ignoreArgs, run != uuid.Nil
}

// nilIfZero returns the id for a field that a request can have.
func nilIfZero(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}

// sendError is a request to continua without an HTTP answer.
type sendError struct {
	cause error
	// connected is true when somebody listens at the address, who can have the request, and
	// gaveUp when the time of the shim for it was over.
	connected, gaveUp bool
}

func (e *sendError) Error() string { return e.cause.Error() }
func (e *sendError) Unwrap() error { return e.cause }

// unreachable reports whether nobody listens at the address of continua: no connection was
// made.
func unreachable(err error) bool {
	var failed *sendError
	return errors.As(err, &failed) && !failed.connected && !failed.gaveUp
}

// lostAnswer reports whether continua can have done what a failed request asked for.
func lostAnswer(err error) bool {
	var answered *apiError
	if errors.As(err, &answered) {
		return answered.failed()
	}
	var failed *sendError
	return errors.As(err, &failed) && failed.connected
}

// errAgentGone is why a call without an attachment does not run after the end of the agent.
var errAgentGone = errors.New("the agent ended first")

// retryable reports whether the same request can succeed later, as it is.
func retryable(err error) bool {
	if errors.Is(err, errAgentGone) {
		return false
	}
	var answered *apiError
	if !errors.As(err, &answered) {
		return true // continua is down, or the connection broke
	}
	switch answered.code {
	case "executor_not_attached", "answer_unread", "executor_attached", "engine_owned_elsewhere", "engine_schema_outdated":
		// Until continua sees the attachment, another session says whether the agent has its
		// result, or the other continua process ends. A continua before #738 answers
		// executor_attached to a withdrawal, until it sees the end of the attachment.
		return true
	}
	return answered.failed()
}

// failed reports whether continua failed at the request, and did not refuse it. What
// payload_damaged says stays true: the recorded value is lost, and nothing changed.
func (e *apiError) failed() bool {
	return e.status >= http.StatusInternalServerError && e.status != http.StatusNotImplemented &&
		e.code != "payload_damaged"
}

// client sends requests to the continua server.
type client struct {
	endpoint string
	http     *http.Client

	mu     sync.Mutex
	header http.Header
}

func newClient(to *Continua) *client {
	transport := to.Transport
	if transport == nil {
		dialing := http.DefaultTransport.(*http.Transport).Clone()
		dialing.DialContext = (&net.Dialer{Timeout: dialTimeout}).DialContext
		transport = dialing
	}
	c := &client{endpoint: strings.TrimRight(to.Endpoint, "/"), header: http.Header{}, http: &http.Client{Transport: transport}}
	if to.Project != "" {
		c.header.Set(projectHeader, to.Project)
	}
	if to.AuthToken != "" {
		c.header.Set("Authorization", "Bearer "+to.AuthToken)
	}
	return c
}

const projectHeader = "X-Continua-Project"

// Do sends one request of a command to the server, and decodes its answer into out. The error
// has the message of the server, or says that no server answered.
func (to *Continua) Do(ctx context.Context, method, path string, body, out any) error {
	err := newClient(to).do(ctx, method, path, body, out)
	var failed *sendError
	if errors.As(err, &failed) {
		return fmt.Errorf("no answer from Continua at %s. Start it with `continua serve`, or set CONTINUA_ENDPOINT "+
			"to the address that it printed: %w", to.Endpoint, err)
	}
	var answered *apiError
	if errors.As(err, &answered) && answered.status == http.StatusUnauthorized {
		return fmt.Errorf("%w. Set CONTINUA_AUTH_TOKEN to the token of the server", err)
	}
	return err
}

// ErrorCode returns the code of an error that the server answered to Do, or "" for another one.
func ErrorCode(err error) string {
	var answered *apiError
	if errors.As(err, &answered) {
		return answered.code
	}
	return ""
}

// join takes the project of the run that the shim joins, unless it has one of its own.
func (c *client) join(project string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.header.Get(projectHeader) == "" {
		c.header.Set(projectHeader, project)
	}
}

// cause says why continua did not record a call or a run.
func (c *client) cause(err error) string {
	if errors.Is(err, errAgentGone) {
		return err.Error()
	}
	var answered *apiError
	if errors.As(err, &answered) {
		return "Continua did not record it: " + strings.TrimSuffix(answered.message, ".")
	}
	var failed *sendError
	if errors.As(err, &failed) && failed.gaveUp {
		return "Continua at " + c.endpoint + " did not answer in time"
	}
	var request *url.Error
	if errors.As(err, &request) {
		err = request.Err // without the URL, which the text has
	}
	return fmt.Sprintf("Continua is not reachable at %s to record it (%v)", c.endpoint, err)
}

// open sends a request and returns the response of one that succeeded.
func (c *client) open(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var encoded bytes.Buffer
	if body != nil {
		enc := json.NewEncoder(&encoded)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(body); err != nil {
			return nil, fmt.Errorf("encode a request to continua: %w", err)
		}
	}
	if encoded.Len() > maxRequestBytes {
		return nil, &apiError{
			status: http.StatusRequestEntityTooLarge, code: "request_too_large", message: "The request is over 64 MiB.",
		}
	}
	var connected atomic.Bool
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		// Again after an idle connection that had ended before it got a part of the request.
		GetConn: func(string) { connected.Store(false) },
		ConnectDone: func(_, _ string, err error) {
			if err == nil {
				connected.Store(true)
			}
		},
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	}), method, c.endpoint+path, &encoded)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	for name, values := range c.header {
		req.Header[name] = values
	}
	c.mu.Unlock()
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, &sendError{err, connected.Load(), ctx.Err() != nil}
	}
	if resp.StatusCode < http.StatusBadRequest {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	answered := contract.EngineConflictError{Code: "http_error"}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answered) != nil || answered.Message == "" {
		answered.Message = "The server at " + c.endpoint + " answered " + resp.Status + "."
	}
	failed := &apiError{status: resp.StatusCode, code: answered.Code, message: answered.Message}
	if answered.RunId != nil {
		failed.run = *answered.RunId
	}
	if answered.IgnoreArgs != nil {
		failed.ignoreArgs = *answered.IgnoreArgs
	}
	return nil, failed
}

// do sends one request and decodes its answer into out, unless out is nil.
func (c *client) do(ctx context.Context, method, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	resp, err := c.open(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return &sendError{fmt.Errorf("read the answer of continua: %w", err), true, ctx.Err() != nil}
	}
	return nil
}

// beginAnswer is the contract's CallBeginResponse.
type beginAnswer struct {
	contract.CallBeginResponse
	// Result and EffectiveArgs keep the digits of large numbers, which the generated fields lose.
	Result        json.RawMessage `json:"result"`
	EffectiveArgs json.RawMessage `json:"effective_args"`
}

// givesOutcome reports whether the answer is the recorded outcome of the call: a result, or the
// error of a call that failed.
func (a *beginAnswer) givesOutcome() bool {
	return a.Action == contract.CallActionReplay || a.Recorded != nil && *a.Recorded
}

// begin journals a call on the run that continua finds for it: also with a CONTINUA_RUN_ID,
// which continua has from the registration, the trace context of the call comes first.
func (c *client) begin(ctx context.Context, call *contract.CallBeginRequest) (*beginAnswer, error) {
	var answer beginAnswer
	if err := c.do(ctx, http.MethodPost, "/v1/calls:resolve", call, &answer); err != nil {
		return nil, err
	}
	return &answer, nil
}

// step is a call that continua told the shim to execute.
type step struct {
	run uuid.UUID
	seq int64
}

// claim waits up to wait for the decision on the gate of the step, and claims it for the call. It
// returns nil when there is none yet.
func (c *client) claim(ctx context.Context, st *step, executorID, clientCallID string, wait time.Duration) (*beginAnswer, error) {
	waitMs := int(wait.Milliseconds())
	var answer *beginAnswer
	err := c.do(ctx, http.MethodPost, fmt.Sprintf("/v1/runs/%s/calls/%d:claim", st.run, st.seq),
		&contract.CallClaimRequest{ClientCallId: clientCallID, ExecutorId: executorID, WaitMs: &waitMs}, &answer)
	return answer, err
}

func (c *client) complete(ctx context.Context, st *step, end *contract.CallCompleteRequest) error {
	return c.do(ctx, http.MethodPost, fmt.Sprintf("/v1/runs/%s/calls/%d:complete", st.run, st.seq), end, nil)
}

func (c *client) abandon(ctx context.Context, st *step, clientCallID string) error {
	return c.do(ctx, http.MethodPost, fmt.Sprintf("/v1/runs/%s/calls/%d:abandon", st.run, st.seq),
		&contract.CallAbandonRequest{ClientCallId: clientCallID}, nil)
}

// cancelled says that the agent cancelled a call that still runs.
func (c *client) cancelled(ctx context.Context, st *step, clientCallID string) error {
	undelivered := true
	return c.complete(ctx, st, &contract.CallCompleteRequest{ClientCallId: clientCallID, Undelivered: &undelivered})
}

// giveBack says that the agent did not get the recorded result of a step. Continua has the
// result already, and so uses no other part of this end.
func (c *client) giveBack(ctx context.Context, st *step, clientCallID string) error {
	text, undelivered := "The agent did not get the recorded result.", true
	return c.complete(ctx, st, &contract.CallCompleteRequest{ClientCallId: clientCallID, Error: &text, Undelivered: &undelivered})
}

// tellRead says that the agent has the recorded result of a step.
func (c *client) tellRead(ctx context.Context, st *step, clientCallID string) error {
	text, undelivered := "The agent has the recorded result.", false
	return c.complete(ctx, st, &contract.CallCompleteRequest{ClientCallId: clientCallID, Error: &text, Undelivered: &undelivered})
}

// delivered says that the agent has the end of a call, which continua has already.
func (c *client) delivered(ctx context.Context, st *step, clientCallID string) error {
	undelivered := false
	return c.complete(ctx, st, &contract.CallCompleteRequest{ClientCallId: clientCallID, Undelivered: &undelivered})
}

// withdraw says that the agent did not get the answer to the begin of a call, which the shim
// does not know, or waits no longer for the decision on its gate, and that the call did not go
// upstream. Continua gives back or abandons what it answered, and gives no answer to a begin of
// the call that comes later.
func (c *client) withdraw(ctx context.Context, executorID, clientCallID string) error {
	return c.do(ctx, http.MethodPost, "/v1/calls:withdraw",
		&contract.CallWithdrawRequest{ExecutorId: executorID, ClientCallId: clientCallID}, nil)
}

func (c *client) putToolCatalog(ctx context.Context, run uuid.UUID, server string, catalog json.RawMessage) error {
	return c.do(ctx, http.MethodPut, "/v1/runs/"+run.String()+"/tool-catalogs/"+url.PathEscape(server), catalog, nil)
}

// link keeps the shim registered and attached as an executor, for as long as it runs.
type link struct {
	client *client
	log    *logger
	// failOpen changes only what the link says about calls while continua is away.
	failOpen bool
	// restart is how long continua can be away before a call does not wait for it.
	restart time.Duration

	// registering holds one registration at a time, so the last one that continua gets has
	// what the shim knows last.
	registering sync.Mutex

	mu       sync.Mutex
	executor contract.ExecutorRegisterRequest
	// registered is true while continua has executor as it is.
	registered bool
	attached   bool
	// lost is why the shim is not attached, and away since when.
	lost error
	away time.Time
	// changed is closed, and replaced, after each attempt to attach and when the
	// attachment ends.
	changed chan struct{}
	// wake asks for an attempt to attach at once.
	wake chan struct{}
}

func newLink(c *client, log *logger, failOpen bool, restart time.Duration, executor *contract.ExecutorRegisterRequest) *link {
	return &link{
		client: c, log: log, failOpen: failOpen, restart: restart, executor: *executor, changed: make(chan struct{}),
		lost: errors.New("it has not answered yet"), away: time.Now(), wake: make(chan struct{}, 1),
	}
}

// run attaches, and attaches again each time that the attachment ends, until ctx ends. No
// call is ready after that.
func (l *link) run(ctx context.Context) {
	defer l.set(false, errAgentGone)
	// up is whether the last message said that continua is there.
	up := true
	for failures := 0; ; failures++ {
		err := l.hold(ctx, func() {
			failures = 0
			if !up {
				l.log.printf("connected to continua at %s again", l.client.endpoint)
				up = true
			}
		})
		if ctx.Err() != nil {
			return
		}
		l.set(false, err)
		// A server that restarts is back after the first attempts.
		if failures == 3 && up {
			up = false
			then := "each tool call fails until it is back"
			if l.failOpen && unreachable(err) {
				then = "tool calls go upstream unrecorded until it is back"
			}
			l.log.printf("no connection to continua at %s (%v): %s", l.client.endpoint, err, then)
		}
		delay := retryDelay(failures)
		if !retryable(err) {
			delay = refusedDelay
		}
		select {
		case <-time.After(delay):
		case <-l.wake:
		case <-ctx.Done():
			return
		}
	}
}

// hold registers the executor, attaches it, and returns when the attachment ended.
func (l *link) hold(ctx context.Context, attached func()) error {
	if err := l.register(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// A connection that breaks without a word is silent.
	silence := time.AfterFunc(attachTimeout, cancel)
	defer silence.Stop()
	l.mu.Lock()
	id := l.executor.ExecutorId
	l.mu.Unlock()
	resp, err := l.client.open(ctx, http.MethodGet, "/v1/executors/"+url.PathEscape(id)+"/attach", nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	l.set(true, nil)
	attached()
	for heartbeat := make([]byte, 64); ; {
		if _, err := resp.Body.Read(heartbeat); err != nil {
			return errors.New("the connection ended")
		}
		silence.Reset(attachTimeout)
	}
}

func (l *link) set(attached bool, lost error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.attached {
		l.away = time.Now()
	}
	l.attached, l.lost = attached, lost
	close(l.changed)
	l.changed = make(chan struct{})
}

// register sends the executor as it is now, unless continua has it already.
func (l *link) register(ctx context.Context) error {
	l.registering.Lock()
	defer l.registering.Unlock()
	l.mu.Lock()
	executor := l.executor
	if !l.attached {
		// A server on another home does not have it.
		l.registered = false
	}
	done := l.registered
	l.mu.Unlock()
	if done {
		return nil
	}
	var registered contract.Executor
	if err := l.client.do(ctx, http.MethodPost, "/v1/executors", &executor, &registered); err != nil {
		return err
	}
	if registered.RunProject != nil {
		l.client.join(*registered.RunProject)
	}
	l.mu.Lock()
	l.registered = l.executor.ClientInfo == executor.ClientInfo
	l.mu.Unlock()
	return nil
}

// identify sets the agent's name and version, which name the run. Continua gets them
// before the next call.
func (l *link) identify(info *contract.ClientInfo) {
	if info == nil || info.Name == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if known := l.executor.ClientInfo; known != nil && known.Name == info.Name && equal(known.Version, info.Version) {
		return
	}
	l.executor.ClientInfo, l.registered = info, false
}

func equal(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// gone reports whether continua is away for longer than a restart takes.
func (l *link) gone() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.attached && time.Since(l.away) > l.restart
}

// ready waits until the executor is attached and continua has it as it is. It returns why
// the shim is not attached when ctx ends first, and at once when continua refused it. When
// continua is gone, it waits for one attempt only.
func (l *link) ready(ctx context.Context) error {
	for attempts := 0; ; attempts++ {
		l.mu.Lock()
		attached, lost, changed := l.attached, l.lost, l.changed
		l.mu.Unlock()
		if attached {
			return l.register(ctx)
		}
		if !retryable(lost) || attempts > 0 && l.gone() {
			return lost
		}
		if attempts == 0 {
			select {
			case l.wake <- struct{}{}:
			default:
			}
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return lost
		}
	}
}

// replayToolCatalog returns the snapshot that a replay run answers tools/list with: the one of
// its source run. A run that does not replay has none (an apiError with status 404).
func (c *client) replayToolCatalog(ctx context.Context, run uuid.UUID, server string) (json.RawMessage, error) {
	var catalog json.RawMessage
	err := c.do(ctx, http.MethodGet, "/v1/runs/"+run.String()+"/tool-catalogs/"+url.PathEscape(server)+"?replay=true", nil, &catalog)
	return catalog, err
}
