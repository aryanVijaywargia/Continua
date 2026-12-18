package shim

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"sync"
	"time"
)

// maxQueued is how many messages without a request wait for the stream of a session that
// the client did not open yet. Older ones are dropped.
const maxQueued = 1000

// stream is one response of the front that messages go to: the stream of a request, or the
// stream of the session (GET).
type stream struct {
	lines [][]byte
	// final is true when the last line answers the request, and ends the stream.
	final bool
	// wake has a value when lines or final changed, or the connection closed.
	wake chan struct{}
}

func newStream() *stream {
	return &stream{wake: make(chan struct{}, 1)}
}

func (st *stream) signal() {
	select {
	case st.wake <- struct{}{}:
	default:
	}
}

// exchange is a request of the client that has no answer yet.
type exchange struct {
	*stream
	// clientID is the id that the client gave the request. The shim and the upstream know
	// the request by another id, which is unique in the session.
	clientID       json.RawMessage
	clientKey, key string
	// end is called once the answer of the shim, the final line, reached the client or not.
	end func(lost bool)
}

// frontConn is the agent of a shim in the HTTP front: the requests of its clients, each
// with a response stream, and the stream of the session for the messages of the upstream
// that belong to no request.
//
// Two clients without a session can share it, and both can use the same id. So each request
// gets an id of the front (frontID), and its answer gets the id of the client back.
type frontConn struct {
	mu sync.Mutex
	// room is signalled when unread gets smaller, or the connection closes.
	room *sync.Cond
	next uint64
	// exchanges are the requests without an answer, by the idKey of their id in the shim,
	// and byClient their keys by the idKey of the id of the client. A client of a session
	// uses an id once, so the second map is for the cancels of such a client.
	exchanges map[string]*exchange
	byClient  map[string]string
	// listener is the stream of the session, and queued what waits for it.
	listener *stream
	queued   [][]byte
	// unread counts the bytes in the streams.
	unread int
	closed bool
}

func newFrontConn() *frontConn {
	c := &frontConn{exchanges: map[string]*exchange{}, byClient: map[string]string{}}
	c.room = sync.NewCond(&c.mu)
	return c
}

// begin opens the stream of a request with the id of the client, and returns its id in the
// shim. ok is false when the connection is closed.
func (c *frontConn) begin(clientID json.RawMessage) (ex *exchange, id json.RawMessage, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, nil, false
	}
	c.next++
	id = json.RawMessage(`"front-` + strconv.FormatUint(c.next, 10) + `"`)
	ex = &exchange{stream: newStream(), clientID: clientID, clientKey: idKey(clientID), key: idKey(id)}
	c.exchanges[ex.key] = ex
	c.byClient[ex.clientKey] = ex.key
	return ex, id, true
}

// frontID returns the id in the shim of a request of the client, which has no answer yet.
func (c *frontConn) frontID(clientID json.RawMessage) (json.RawMessage, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key, ok := c.byClient[idKey(clientID)]
	if !ok {
		return nil, false
	}
	return json.RawMessage(`"` + key[1:] + `"`), true
}

// leave ends the stream of a request whose client is gone, or did not get its last line. An
// answer that came for it is lost then, and an answer that comes later does not find it.
func (c *frontConn) leave(ex *exchange) {
	c.mu.Lock()
	c.forget(ex)
	for _, line := range ex.lines {
		c.unread -= len(line)
	}
	ex.lines = nil
	c.room.Broadcast()
	c.mu.Unlock()
	c.ended(ex, true)
}

// ended tells the shim whether the client of the request got its answer, once.
func (c *frontConn) ended(ex *exchange, lost bool) {
	c.mu.Lock()
	end := ex.end // set with the answer
	ex.end = nil
	c.mu.Unlock()
	if end != nil {
		end(lost)
	}
}

// forget removes a request from the maps. The caller holds mu.
func (c *frontConn) forget(ex *exchange) {
	if c.exchanges[ex.key] == ex {
		delete(c.exchanges, ex.key)
	}
	if c.byClient[ex.clientKey] == ex.key {
		delete(c.byClient, ex.clientKey)
	}
}

// listen opens the stream of the session. It ends the one before.
func (c *frontConn) listen() (st *stream, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, false
	}
	if c.listener != nil {
		c.endListener()
	}
	st = newStream()
	c.listener = st
	for _, line := range c.queued {
		c.push(st, line)
	}
	c.queued = nil
	return st, true
}

// stopListening ends the stream of the session when it is st: its client is gone.
func (c *frontConn) stopListening(st *stream) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.listener == st {
		c.endListener()
	}
}

// endListener drops the stream of the session. The caller holds mu.
func (c *frontConn) endListener() {
	for _, line := range c.listener.lines {
		c.unread -= len(line)
	}
	c.listener.lines, c.listener.final = nil, true
	c.listener.signal()
	c.listener = nil
	c.room.Broadcast()
}

// take returns the lines of the stream. done is true when the stream has ended after them.
func (c *frontConn) take(st *stream) (lines [][]byte, done bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	lines, st.lines = st.lines, nil
	for _, line := range lines {
		c.unread -= len(line)
	}
	c.room.Broadcast()
	return lines, st.final || c.closed
}

// push adds a line to a stream. The caller holds mu.
func (c *frontConn) push(st *stream, line []byte) {
	st.lines = append(st.lines, line)
	c.unread += len(line)
	st.signal()
}

func (c *frontConn) write(line []byte) {
	c.send(line, "", nil)
}

func (c *frontConn) relay(line []byte, related string) {
	c.send(line, related, nil)
}

func (c *frontConn) answer(line []byte, end func(lost bool)) {
	if !c.send(line, "", end) {
		end(true)
	}
}

// send passes a message to the stream that it belongs to: an answer ends the stream of its
// request, a message that came with the response to a request goes to the stream of that
// request, and any other one to the stream of the session. It returns false for an answer
// that no client waits for any more. end goes with the answer to its request.
func (c *frontConn) send(line []byte, related string, end func(lost bool)) (sent bool) {
	m := parseMessage(line)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	if m.isResponse() {
		ex := c.exchanges[idKey(m.id)]
		if ex == nil {
			return false // the client left
		}
		c.forget(ex)
		c.push(ex.stream, withID(line, m.id, ex.clientID))
		ex.final, ex.end = true, end
		return true
	}
	if ex := c.exchanges[related]; ex != nil {
		c.push(ex.stream, line)
		return true
	}
	if c.listener != nil {
		c.push(c.listener, line)
		return true
	}
	if len(c.queued) == maxQueued {
		c.queued = c.queued[1:]
	}
	c.queued = append(c.queued, line)
	return true
}

func (c *frontConn) waitForRoom() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.unread > maxUnread && !c.closed {
		c.room.Wait()
	}
}

// close waits until the clients have read every message, or ctx ends, and then ends every
// stream.
func (c *frontConn) close(ctx context.Context) {
	defer context.AfterFunc(ctx, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.room.Broadcast()
	})()
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.unread > 0 && ctx.Err() == nil {
		c.room.Wait()
	}
	c.closed = true
	for _, ex := range c.exchanges {
		ex.signal()
	}
	if c.listener != nil {
		c.listener.signal()
	}
	c.room.Broadcast()
}

// withID returns the message with the id to in place of from. A message that is not valid
// JSON, which the shim passes on as it came, keeps its other bytes.
func withID(line []byte, from, to json.RawMessage) []byte {
	var fields map[string]json.RawMessage
	if json.Unmarshal(line, &fields) != nil {
		return bytes.Replace(line, from, to, 1)
	}
	fields["id"] = to
	return encodeFields(fields)
}

// encodeFields encodes the fields of a message as one line.
func encodeFields(fields map[string]json.RawMessage) []byte {
	var line bytes.Buffer
	enc := json.NewEncoder(&line)
	enc.SetEscapeHTML(false)
	// The values are JSON that a decoder read before.
	_ = enc.Encode(fields)
	return line.Bytes()
}

// handlerTransport sends the requests of a shim to a handler in the same process. The body
// of a response has what the handler writes, at the time that it writes it, so a stream
// works too.
type handlerTransport struct {
	handler http.Handler
}

func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// The shim learns from the connection whether continua can have the request. The
	// handler gets each one.
	if trace := httptrace.ContextClientTrace(req.Context()); trace != nil && trace.GotConn != nil {
		trace.GotConn(httptrace.GotConnInfo{})
	}
	body, pipe := io.Pipe()
	w := &pipeResponse{header: http.Header{}, body: pipe, started: make(chan struct{})}
	in := req.Clone(req.Context())
	in.RequestURI = req.URL.RequestURI()
	go func() {
		defer func() { _ = pipe.Close() }()
		defer w.WriteHeader(http.StatusOK) // a handler that wrote nothing answered 200
		t.handler.ServeHTTP(w, in)
	}()
	select {
	case <-w.started:
	case <-req.Context().Done():
		_ = body.Close()
		return nil, req.Context().Err()
	}
	return &http.Response{
		Status: strconv.Itoa(w.status) + " " + http.StatusText(w.status), StatusCode: w.status,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: w.sent, Body: body, ContentLength: -1, Request: req,
	}, nil
}

// pipeResponse is the response writer of a handlerTransport.
type pipeResponse struct {
	header, sent http.Header
	body         *io.PipeWriter
	status       int
	started      chan struct{}
}

func (w *pipeResponse) Header() http.Header { return w.header }

func (w *pipeResponse) WriteHeader(status int) {
	if w.sent != nil {
		return
	}
	w.status, w.sent = status, w.header.Clone()
	close(w.started)
}

func (w *pipeResponse) Write(p []byte) (int, error) {
	w.WriteHeader(http.StatusOK)
	return w.body.Write(p)
}

// Flush does nothing: each write waits until the reader has it.
func (*pipeResponse) Flush() {}

// SetWriteDeadline does nothing: the pipe has no write timeout.
func (*pipeResponse) SetWriteDeadline(time.Time) error { return nil }
