package shim

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// notifyTimeout bounds a message without an answer: the messages after it wait for it.
	notifyTimeout = 30 * time.Second
	// streamRetry is the time before a broken stream is opened again, unless the upstream
	// gave another one, and maxStreamRetries how often that can fail in a row.
	streamRetry      = time.Second
	maxStreamRetries = 5
)

// remote is a Streamable HTTP upstream. The messages of the agent show which revision of
// MCP it speaks.
//
// Up to 2025-11-25 the agent initializes the connection. The upstream can then give it a
// session, which each later request names, send messages on a stream of its own, and end
// the stream of a response early for the client to resume it.
//
// From 2026-07-28 on, each request stands alone and repeats parts of its body in headers.
// The end of its stream cancels it.
type remote struct {
	shim   *shim
	url    string
	header http.Header
	http   *http.Client
	// connections are the connections of http, which only this upstream uses.
	connections *http.Transport
	// ctx ends when the shim closes the upstream.
	ctx  context.Context
	stop context.CancelFunc
	// requests counts the requests in flight, without subscriptions/listen.
	requests *tracker

	mu sync.Mutex
	// initialize is the initialize request of the agent, or nil before one.
	initialize *message
	// session and version are what the answer to initialize gave.
	session, version string
	// cancels ends the request with this idKey.
	cancels map[string]context.CancelFunc

	// renewing holds one new session at a time.
	renewing sync.Mutex
}

func newRemote(s *shim, address string, header http.Header) *remote {
	r := &remote{shim: s, url: address, header: header, requests: newTracker(), cancels: map[string]context.CancelFunc{}}
	r.ctx, r.stop = context.WithCancel(s.ctx)
	// Any code of the process can close the idle connections of http.DefaultTransport, and a
	// response can be lost then.
	r.connections = http.DefaultTransport.(*http.Transport).Clone()
	r.http = &http.Client{Transport: r.connections, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		// A redirect that makes the POST a GET loses the message, and another host, or one
		// without TLS, must not get the headers of this one.
		first := via[0]
		if req.Method != first.Method || req.URL.Host != first.URL.Host || len(via) > 5 ||
			first.URL.Scheme == "https" && req.URL.Scheme != "https" {
			return http.ErrUseLastResponse
		}
		return nil
	}}
	return r
}

// ended never ends: each request to a remote upstream fails on its own.
func (r *remote) ended() <-chan struct{} { return nil }

// send posts the message. A request goes on in the background, and so does a cancellation: an
// upstream that is busy with the call may not accept it, and the agent can cancel other calls too.
// The shim waits until the upstream accepted any other message, so the messages after it arrive
// after it.
func (r *remote) send(m *message) (sent bool, err error) {
	r.mu.Lock()
	if m.method == methodInitialize {
		r.initialize, r.session, r.version = m, "", ""
	}
	legacy := r.initialize != nil
	r.mu.Unlock()

	if m.method == methodCancelled && !legacy {
		r.mu.Lock()
		cancel := r.cancels[m.cancelledKey()]
		r.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return true, nil
	}
	if m.isRequest() {
		r.start(m)
		return true, nil
	}
	if m.method == methodCancelled {
		notice := *m
		r.requests.add()
		go func() {
			defer r.requests.done()
			r.notify(&notice)
		}()
		return true, nil
	}
	r.notify(m)
	return true, nil
}

// notify posts a message that gets no response.
func (r *remote) notify(m *message) {
	ctx, cancel := context.WithTimeout(r.ctx, notifyTimeout)
	defer cancel()
	resp, _, err := r.post(ctx, m)
	if err == nil {
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode >= http.StatusMultipleChoices {
			err = statusError(resp)
		}
	}
	if err != nil {
		r.shim.log.printf("the MCP server %s did not accept a message: %v", r.shim.cfg.Server, err)
		return
	}
	if m.method == methodInitialized {
		go r.listen()
	}
}

// start sends a request and handles its response in the background.
func (r *remote) start(m *message) {
	ctx, cancel := context.WithCancel(r.ctx)
	key := idKey(m.id)
	r.mu.Lock()
	r.cancels[key] = cancel
	r.mu.Unlock()
	if m.method != methodListen {
		r.requests.add()
	}
	go func() {
		defer cancel()
		sent, err := r.request(ctx, m)
		r.mu.Lock()
		delete(r.cancels, key)
		r.mu.Unlock()
		switch {
		case err == nil || r.ctx.Err() != nil:
		case ctx.Err() != nil:
			r.shim.cutOff(m, sent) // the agent cancelled it, and no result can come
		default:
			r.shim.failed(m, sent, err)
		}
		if m.method != methodListen {
			r.requests.done()
		}
	}()
}

// request posts a request and gives the shim its response. With an error there is none,
// and sent is false when the upstream did not run the request for sure.
func (r *remote) request(ctx context.Context, m *message) (sent bool, err error) {
	r.mu.Lock()
	session := r.session
	r.mu.Unlock()
	resp, sent, err := r.post(ctx, m)
	if err == nil && resp.StatusCode == http.StatusNotFound && session != "" && m.method != methodInitialize {
		// The upstream ended the session, so it did not look at the request.
		_ = resp.Body.Close()
		if err := r.renew(ctx, session); err != nil {
			return false, fmt.Errorf("its session ended, and it gave no new one: %w", err)
		}
		resp, sent, err = r.post(ctx, m)
	}
	if err != nil {
		return sent, err
	}
	return r.receive(ctx, m, resp, func(line []byte) {
		if m.method == methodInitialize {
			r.initialized(resp, line)
		}
		r.shim.fromUpstreamFor(line, idKey(m.id))
	})
}

// receive reads the response to m, and each message that comes before it, from resp.
func (r *remote) receive(
	ctx context.Context, m *message, resp *http.Response, handle func(line []byte),
) (sent bool, err error) {
	defer func() { _ = resp.Body.Close() }()
	answered := false
	deliver := func(data []byte) {
		line, ok := oneLine(data)
		if !ok {
			return
		}
		if got := parseMessage(line); got.isResponse() && idKey(got.id) == idKey(m.id) {
			answered = true
		}
		handle(line)
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	switch {
	case resp.StatusCode < http.StatusMultipleChoices && mediaType == "text/event-stream":
		return true, r.stream(ctx, resp, deliver, &answered)
	case mediaType == "application/json":
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return true, err
		}
		if got := parseMessage(body); got.isResponse() && idKey(got.id) == idKey(m.id) {
			deliver(body)
			return true, nil
		}
		resp.Body = io.NopCloser(bytes.NewReader(body))
	}
	if resp.StatusCode < http.StatusMultipleChoices {
		return true, fmt.Errorf("it answered HTTP %s without a response", resp.Status)
	}
	// With a 303 the outcome of the request is at another address. A server that times out, or
	// has a status of 500 or more, can have run it. With any other status it refused it.
	sent = resp.StatusCode == http.StatusSeeOther || resp.StatusCode == http.StatusRequestTimeout ||
		resp.StatusCode >= http.StatusInternalServerError
	return sent, statusError(resp)
}

// stream reads a response that is a stream of events. When the stream ends before the
// answer, it resumes it after the last event that has an id. Only an upstream before
// 2026-07-28 gives ids.
func (r *remote) stream(ctx context.Context, resp *http.Response, deliver func([]byte), answered *bool) error {
	last := ""
	delay := streamRetry
	for failures := 0; ; {
		err := readEvents(resp.Body, func(e *event) {
			failures = 0
			e.resume(&last, &delay)
			if e.name == "" {
				deliver(e.data)
			}
		})
		_ = resp.Body.Close()
		if *answered {
			return nil
		}
		if err == nil {
			err = errors.New("the stream ended before the answer")
		}
		if last == "" || ctx.Err() != nil {
			return err
		}
		for {
			failures++
			if failures > maxStreamRetries || !sleep(ctx, delay) {
				return err
			}
			var status int
			if resp, status = r.open(ctx, last); resp != nil {
				break
			}
			if status >= http.StatusBadRequest && status < http.StatusInternalServerError {
				return err
			}
		}
	}
}

// listen receives the messages that a 2025 upstream sends on a stream of its own. An
// upstream without one answers 405.
func (r *remote) listen() {
	last := ""
	delay := streamRetry
	r.mu.Lock()
	session := r.session
	r.mu.Unlock()
	for failures := 0; ; failures++ {
		resp, status := r.open(r.ctx, last)
		if resp != nil {
			_ = readEvents(resp.Body, func(e *event) {
				failures = 0
				e.resume(&last, &delay)
				if line, ok := oneLine(e.data); ok && e.name == "" {
					r.shim.fromUpstream(line)
				}
			})
			_ = resp.Body.Close()
		}
		if status >= http.StatusBadRequest && status < http.StatusInternalServerError ||
			!sleep(r.ctx, delay<<min(failures, maxStreamRetries)) {
			return
		}
		r.mu.Lock()
		ended := r.session != session
		r.mu.Unlock()
		if ended {
			return // the new session has a stream of its own
		}
	}
}

// open opens the stream of the upstream, or resumes the one that had the event last. The
// response is nil when the upstream gives no stream.
func (r *remote) open(ctx context.Context, last string) (resp *http.Response, status int) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.url, http.NoBody)
	if err != nil {
		return nil, 0
	}
	r.addHeaders(req)
	req.Header.Set("Accept", "text/event-stream")
	if last != "" {
		req.Header.Set("Last-Event-ID", last)
	}
	resp, err = r.http.Do(req)
	if err != nil {
		return nil, 0
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, max(resp.StatusCode, http.StatusBadRequest)
	}
	return resp, resp.StatusCode
}

// initialized takes the session from the response to initialize.
func (r *remote) initialized(resp *http.Response, line []byte) {
	m := parseMessage(line)
	if !m.isResponse() {
		return
	}
	var result struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(m.result, &result)
	r.shim.catalog.changed()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.session, r.version = resp.Header.Get("Mcp-Session-Id"), result.ProtocolVersion
}

// renew opens a new session in place of the one that the upstream ended, with the
// initialize request of the agent. The agent does not see it: a stdio server has no
// sessions.
func (r *remote) renew(ctx context.Context, ended string) error {
	r.renewing.Lock()
	defer r.renewing.Unlock()
	r.mu.Lock()
	initialize := r.initialize
	renewed := r.session != ended
	r.mu.Unlock()
	if renewed {
		return nil // another request did
	}
	resp, _, err := r.post(ctx, initialize)
	if err != nil {
		return err
	}
	if _, err := r.receive(ctx, initialize, resp, func(line []byte) { r.initialized(resp, line) }); err != nil {
		return err
	}
	line := []byte(`{"jsonrpc":"2.0","method":"` + methodInitialized + `"}`)
	_, err = r.send(&message{line: line, method: methodInitialized})
	return err
}

// post sends a message. With an error, sent is false when no connection got it.
func (r *remote) post(ctx context.Context, m *message) (resp *http.Response, sent bool, err error) {
	var connected atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.url, bytes.NewReader(bytes.TrimRight(m.line, "\r\n")))
	if err != nil {
		return nil, false, err
	}
	r.addHeaders(req)
	if m.method == methodInitialize {
		req.Header.Del("Mcp-Session-Id") // it asks for a new one
		req.Header.Del("MCP-Protocol-Version")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if meta := m.meta(); meta.ProtocolVersion != "" {
		r.addRequestHeaders(req, m, meta.ProtocolVersion)
	}
	resp, err = r.http.Do(req)
	var failed *url.Error
	if errors.As(err, &failed) {
		err = failed.Err // without the URL, which can hold a secret
	}
	return resp, connected.Load(), err
}

// addHeaders adds the headers of the user and of the session.
func (r *remote) addHeaders(req *http.Request) {
	for name, values := range r.header {
		req.Header[name] = values
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.session != "" {
		req.Header.Set("Mcp-Session-Id", r.session)
	}
	if r.version != "" {
		req.Header.Set("MCP-Protocol-Version", r.version)
	}
}

// addRequestHeaders adds the parts of the body that 2026-07-28 repeats in headers.
func (r *remote) addRequestHeaders(req *http.Request, m *message, version string) {
	req.Header.Set("MCP-Protocol-Version", version)
	req.Header.Set("Mcp-Method", m.method)
	fields := m.fields()
	var name string
	switch m.method {
	case methodToolsCall, "prompts/get":
		_ = json.Unmarshal(fields["name"], &name)
	case "resources/read":
		_ = json.Unmarshal(fields["uri"], &name)
	case methodTasksGet, methodTasksUpdate, methodTasksCancel:
		_ = json.Unmarshal(fields["taskId"], &name)
	default:
		return
	}
	req.Header.Set("Mcp-Name", headerText(name))
	if m.method == methodToolsCall {
		addParamHeaders(req.Header, r.shim.catalog.inputSchema(name), fields["arguments"])
	}
}

// addParamHeaders repeats each argument whose schema has x-mcp-header in a header. The
// schema is from the last tools/list of the agent. An agent that did not list the tools
// gets the error of the upstream.
func addParamHeaders(header http.Header, schema, args json.RawMessage) {
	var node struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Header     string                     `json:"x-mcp-header"`
	}
	if args == nil || json.Unmarshal(schema, &node) != nil {
		return
	}
	if node.Header != "" {
		var text string
		if json.Unmarshal(args, &text) != nil {
			text = string(args) // an integer or a boolean
		}
		if string(args) != "null" {
			header.Set("Mcp-Param-"+node.Header, headerText(text))
		}
		return
	}
	var values map[string]json.RawMessage
	if json.Unmarshal(args, &values) != nil {
		return
	}
	for name, property := range node.Properties {
		addParamHeaders(header, property, values[name])
	}
}

// headerText is text as a header value: as it is, or in Base64 when a header cannot have
// it.
func headerText(text string) string {
	encoded := strings.HasPrefix(text, "=?base64?") && strings.HasSuffix(text, "?=")
	plain := !encoded && strings.Trim(text, " \t") == text
	for i := range len(text) {
		if b := text[i]; b != '\t' && (b < ' ' || b > '~') {
			plain = false
		}
	}
	if plain {
		return text
	}
	return "=?base64?" + base64.StdEncoding.EncodeToString([]byte(text)) + "?="
}

// close waits for the requests in flight and ends the session.
func (r *remote) close(e *ending) int {
	defer r.connections.CloseIdleConnections()
	waiting, cancel := e.within(closeStep, 0)
	defer cancel()
	r.requests.wait(waiting.Done())
	r.stop()
	r.mu.Lock()
	session := r.session
	r.mu.Unlock()
	if session == "" {
		return 0
	}
	goodbye, cancel := e.within(2*time.Second, 400*time.Millisecond)
	defer cancel()
	if req, err := http.NewRequestWithContext(goodbye, http.MethodDelete, r.url, http.NoBody); err == nil {
		r.addHeaders(req)
		if resp, err := r.http.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}
	return 0
}

// statusError is a response with an error status, with the start of its text.
func statusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	text := strings.TrimSpace(string(body))
	if m := parseMessage(body); m.rpcError != nil {
		text = errorText(m.rpcError)
	}
	if location, err := resp.Location(); err == nil {
		// The rest of the address can have a secret.
		location.User, location.RawQuery, location.Fragment = nil, "", ""
		text = "it redirects to " + location.String()
	}
	if len(text) > 300 {
		text = strings.ToValidUTF8(text[:300], "") + "..."
	}
	if text == "" {
		return fmt.Errorf("it answered HTTP %s", resp.Status)
	}
	return fmt.Errorf("it answered HTTP %s: %s", resp.Status, text)
}

var lineBreaks = regexp.MustCompile(`[\r\n]+`)

// oneLine returns a JSON message as a line of the stdio transport. It changes only a
// message that has a line break between its values, also one that is not valid JSON.
func oneLine(data []byte) (line []byte, ok bool) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, false
	}
	if bytes.ContainsAny(data, "\r\n") {
		var compact bytes.Buffer
		if json.Compact(&compact, data) == nil {
			data = compact.Bytes()
		} else {
			data = lineBreaks.ReplaceAll(data, []byte(" "))
		}
	}
	return append(bytes.Clone(data), '\n'), true
}

// event is one server-sent event.
type event struct {
	// name is the type of the event, "" for a message.
	name string
	id   string
	data []byte
	// retry is the time before the stream is opened again, or 0.
	retry time.Duration
}

// resume takes over where, and after what time, the stream goes on after this event.
func (e *event) resume(last *string, delay *time.Duration) {
	if e.id != "" {
		*last = e.id
	}
	if e.retry > 0 {
		*delay = e.retry
	}
}

// readEvents calls handle for each event of a stream that has data, an id or a retry
// time. It returns nil at the end of the stream.
func readEvents(r io.Reader, handle func(*event)) error {
	lines := bufio.NewScanner(r)
	lines.Buffer(nil, math.MaxInt)
	lines.Split(eventLines())
	var e event
	for first := true; lines.Scan(); first = false {
		line := lines.Bytes()
		if first {
			line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
		}
		if len(line) == 0 {
			if e.data = bytes.TrimSuffix(e.data, []byte("\n")); len(e.data) > 0 || e.id != "" || e.retry > 0 {
				handle(&e)
			}
			e = event{}
			continue
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			if e.name = string(value); e.name == "message" {
				e.name = ""
			}
		case "data":
			e.data = append(append(e.data, value...), '\n')
		case "id":
			e.id = string(value)
		case "retry":
			if ms, err := strconv.Atoi(string(value)); err == nil {
				e.retry = time.Duration(ms) * time.Millisecond
			}
		}
	}
	// An event without the empty line after it is not complete.
	return lines.Err()
}

// eventLines splits a stream at LF, CR or CRLF. A line that ends with CR is complete
// before the next byte comes, so an LF there belongs to it and not to the next line.
func eventLines() bufio.SplitFunc {
	afterCR, searched := false, 0
	return func(data []byte, _ bool) (advance int, line []byte, err error) {
		start := 0
		if afterCR && len(data) > 0 && data[0] == '\n' {
			start = 1
		}
		from := max(start, searched)
		end := bytes.IndexAny(data[from:], "\r\n")
		if end < 0 {
			searched = len(data) // the next call has the same data and more
			return 0, nil, nil
		}
		end += from
		afterCR, searched = data[end] == '\r', 0
		return end + 1, data[start:end], nil
	}
}
