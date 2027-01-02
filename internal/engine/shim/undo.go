package shim

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
)

// The undo of a run (#603). The user starts it in Continua, and its compensations are calls of the
// MCP servers that the run used. A shim has the connection to its server and the credentials for
// it, so it asks continua for compensations while it is attached, and sends each one upstream on
// the connection of the agent. The agent sees nothing of it: neither the request, which has an id
// that no agent uses, nor the response.
//
// Continua gives a shim one compensation at a time, and only one of a run that used the same
// upstream in the same directory. When the outcome of one is unknown, continua decides whether it
// may run again.

const (
	// pollTimeout is more than the 25 seconds that continua holds a poll.
	pollTimeout = 40 * time.Second
	// unsupportedDelay is the time before the next poll of a continua that has no undo.
	unsupportedDelay = time.Minute
	// compensationTimeout is how long the answer of the MCP server to a compensation can take
	// before its outcome counts as unknown. An answer that comes later still counts.
	compensationTimeout = 10 * time.Minute
	// lostDelay is the time before the next compensation after one without an answer. It doubles
	// with each such one in a row.
	lostDelay = time.Second
	// idempotencyKeyMeta is the _meta field of a compensation with its idempotency key.
	idempotencyKeyMeta = "continua/idempotencyKey"
)

// undos has the compensations that the shim sent upstream.
type undos struct {
	// ready is closed when the upstream takes requests: the agent has initialized the connection,
	// or has made a request that stands alone (2026-07-28).
	ready chan struct{}

	mu       sync.Mutex
	isReady  bool
	metadata map[string]any
	// sent has the compensations without an answer, by the idKey of their request.
	sent map[string]*compensation
}

// compensation is one compensation that this shim runs.
type compensation struct {
	*undoWork
	message message
	// ended gets the outcome, once.
	ended chan undoEnd
}

// undoEnd is the outcome of a compensation: what the MCP server answered or that this is unknown, or
// why the request did not go upstream.
type undoEnd struct {
	*contract.CallCompleteRequest
	notSent *contract.CallAbandonRequest
}

// answered reports whether the MCP server gave an outcome.
func (e undoEnd) answered() bool { return e.notSent == nil && e.OutcomeUnknown == nil }

// undoWork is the contract's ExecutorWork.
type undoWork struct {
	contract.ExecutorWork
	// Args keeps the digits of large numbers, which the generated field loses.
	Args json.RawMessage `json:"args"`
}

func newUndos() *undos {
	return &undos{ready: make(chan struct{}), sent: map[string]*compensation{}}
}

// sees learns from a message of the agent that went upstream whether the upstream takes requests,
// and what a request of the agent says about it (2026-07-28).
func (u *undos) sees(m *message) {
	metadata := map[string]any{}
	if m.method != methodInitialized {
		meta := m.meta()
		if !m.isRequest() || meta.ProtocolVersion < sessionlessVersion {
			return
		}
		metadata["io.modelcontextprotocol/protocolVersion"] = meta.ProtocolVersion
		// No capabilities: nobody would answer a question of the server.
		metadata["io.modelcontextprotocol/clientCapabilities"] = struct{}{}
		if meta.ClientInfo != nil {
			metadata["io.modelcontextprotocol/clientInfo"] = meta.ClientInfo
		}
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.metadata = metadata
	if !u.isReady {
		u.isReady = true
		close(u.ready)
	}
}

// add makes the request of the compensation.
func (u *undos) add(work *undoWork) *compensation {
	u.mu.Lock()
	defer u.mu.Unlock()
	metadata := map[string]any{idempotencyKeyMeta: work.IdempotencyKey}
	for name, value := range u.metadata {
		metadata[name] = value
	}
	name, _ := json.Marshal(work.Tool)
	meta, _ := json.Marshal(metadata) // strings, and what a decoder read
	params := encodeFields(map[string]json.RawMessage{"name": name, "arguments": work.Args, "_meta": meta})
	id := json.RawMessage(`"continua-undo-` + uuid.NewString() + `"`)
	c := &compensation{undoWork: work, ended: make(chan undoEnd, 1), message: parseMessage(encodeFields(
		map[string]json.RawMessage{
			"jsonrpc": json.RawMessage(`"2.0"`), "id": id, "method": json.RawMessage(`"` + methodToolsCall + `"`), "params": params,
		}))}
	u.sent[idKey(id)] = c
	return c
}

// take returns the compensation of the request with the id, which has its outcome now, or nil when
// the request is one of the agent.
func (u *undos) take(id json.RawMessage) *compensation {
	u.mu.Lock()
	defer u.mu.Unlock()
	key := idKey(id)
	c := u.sent[key]
	delete(u.sent, key)
	return c
}

// answered takes the response of the upstream to a compensation, and returns false for any other
// message.
func (u *undos) answered(m *message) bool {
	c := u.take(m.id)
	if c == nil {
		return false
	}
	end := undoEnd{CallCompleteRequest: &contract.CallCompleteRequest{}}
	switch {
	case m.result != nil:
		var result struct {
			IsError    *bool  `json:"isError"`
			ResultType string `json:"resultType"`
		}
		_ = json.Unmarshal(m.result, &result)
		if result.ResultType != "" && result.ResultType != "complete" {
			text := fmt.Sprintf("The MCP server did not finish the undo: it answered with a result of the type %q.", result.ResultType)
			end.Error = &text
			break
		}
		end.Result, end.IsError = m.result, result.IsError
	case m.rpcError != nil:
		text := errorText(m.rpcError)
		end.Error = &text
	default:
		end = unknownEnd("The MCP server answered, but Continua cannot read the answer: it is not a valid JSON-RPC response. The undo may have run.")
	}
	c.ended <- end
	return true
}

// failed takes a request without a response, and returns false for one of the agent.
func (u *undos) failed(m *message, sent bool, cause error) bool {
	c := u.take(m.id)
	if c == nil {
		return false
	}
	if sent {
		c.ended <- unknownEnd(fmt.Sprintf("The answer of the MCP server is lost: %v. The undo may have run.", cause))
	} else {
		text := cause.Error()
		c.ended <- undoEnd{notSent: &contract.CallAbandonRequest{Reason: &text}}
	}
	return true
}

// upstreamEnded fails every compensation: a stdio upstream has ended.
func (u *undos) upstreamEnded() {
	u.mu.Lock()
	lost := make([]*message, 0, len(u.sent))
	for _, c := range u.sent {
		lost = append(lost, &c.message)
	}
	u.mu.Unlock()
	for _, m := range lost {
		u.failed(m, true, errUpstreamEnded)
	}
}

func unknownEnd(text string) undoEnd {
	unknown := true
	return undoEnd{CallCompleteRequest: &contract.CallCompleteRequest{Error: &text, OutcomeUnknown: &unknown}}
}

// runUndos runs compensations until the agent or the upstream is gone.
func (s *shim) runUndos() {
	select {
	case <-s.undos.ready:
	case <-s.attached.Done():
		return
	}
	last := ""
	for failures, lost := 0, 0; ; {
		select {
		case <-s.upstream.ended():
			return
		default:
		}
		began := time.Now()
		work, err := s.nextUndo()
		switch {
		case s.attached.Err() != nil && work == nil:
			return
		case err == nil && work == nil && time.Since(began) > time.Second:
			failures = 0
			continue
		case err == nil && work != nil && work.ClientCallId != last:
			failures, last = 0, work.ClientCallId
			if s.compensate(work) {
				lost = 0
				continue
			}
			// Continua can give it again at once, and the MCP server may need time.
			lost++
			if !sleep(s.attached, lostDelay<<min(lost-1, 3)) {
				return
			}
			continue
		}
		// Continua is away, stops, or did not take the end of the last compensation.
		delay := retryDelay(failures)
		if err != nil && !retryable(err) {
			delay = unsupportedDelay
		}
		failures++
		if !sleep(s.attached, delay) {
			return
		}
	}
}

// nextUndo asks continua for a compensation. It returns nil when there is none for a while.
func (s *shim) nextUndo() (*undoWork, error) {
	if err := s.link.ready(s.attached); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(s.attached, pollTimeout)
	defer cancel()
	resp, err := s.client.open(ctx, http.MethodPost, "/v1/executors/poll",
		&contract.ExecutorPollRequest{ExecutorId: s.executorID, Servers: []string{s.cfg.Server}})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var work undoWork
	switch err := json.NewDecoder(resp.Body).Decode(&work); {
	case resp.StatusCode == http.StatusNoContent || errors.Is(err, io.EOF):
		return nil, nil
	case err != nil:
		return nil, &sendError{err, true, ctx.Err() != nil}
	}
	return &work, nil
}

// compensate runs one compensation, and returns when continua has its outcome. answered is false
// when the MCP server gave none.
func (s *shim) compensate(work *undoWork) (answered bool) {
	s.answers.add()
	c := s.undos.add(work)
	if s.attached.Err() != nil {
		s.undos.failed(&c.message, false, errAgentGone)
	} else if sent, err := s.upstream.send(&c.message); err != nil {
		s.undos.failed(&c.message, sent, err)
	}
	timeout := time.NewTimer(compensationTimeout)
	defer timeout.Stop()
	select {
	case end := <-c.ended:
		s.records.add()
		s.answers.done()
		s.recordUndo(c, end)
		s.records.done()
		return end.answered()
	case <-timeout.C:
	case <-s.ctx.Done():
		s.answers.done()
		return false // the server marks it at the end of the attachment
	}
	s.recordUndo(c, unknownEnd(fmt.Sprintf("The MCP server did not answer within %s. The undo may have run.", compensationTimeout)))
	go func() {
		defer s.answers.done()
		select {
		case end := <-c.ended:
			if end.answered() || end.notSent != nil {
				s.recordUndo(c, end)
			}
		case <-s.attached.Done(): // the shim waits no longer for it
		}
	}()
	return false
}

// recordUndo tells continua how the compensation ended, until continua has it.
func (s *shim) recordUndo(c *compensation, end undoEnd) {
	path := func(action string) string {
		return fmt.Sprintf("/v1/runs/%s/calls/%d:%s?project_id=%s", c.RunId, c.Seq, action, c.ProjectId)
	}
	record := func(ctx context.Context) error {
		if end.notSent != nil {
			end.notSent.ClientCallId = c.ClientCallId
			return s.client.do(ctx, http.MethodPost, path("abandon"), end.notSent, nil)
		}
		end.ClientCallId = c.ClientCallId
		err := s.client.do(ctx, http.MethodPost, path("complete"), end.CallCompleteRequest, nil)
		var answered *apiError
		if end.Result != nil && errors.As(err, &answered) && answered.status == http.StatusRequestEntityTooLarge {
			end.Result = json.RawMessage(`{"content":[{"type":"text","text":"The result was too large to record."}]}`)
			err = s.client.do(ctx, http.MethodPost, path("complete"), end.CallCompleteRequest, nil)
		}
		return err
	}
	s.persist("the end of the undo "+s.cfg.Server+"/"+c.Tool, record, record(s.ctx))
}
