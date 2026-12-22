package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// decoder turns the server-sent events of one API into stream events.
type decoder interface {
	// decode handles one server-sent event. done reports the end of the turn.
	decode(event string, data []byte) (events []Event, done bool, err error)
}

// eventStream implements Stream over a text/event-stream response body.
type eventStream struct {
	body      io.ReadCloser
	lines     *bufio.Reader
	sent      http.Header // of the request
	dec       decoder
	pending   []Event
	cur       Event
	err       error
	ended     bool
	closeOnce sync.Once
	closeErr  error
}

func newEventStream(resp *http.Response, dec decoder) *eventStream {
	return &eventStream{body: resp.Body, lines: bufio.NewReader(resp.Body), sent: resp.Request.Header, dec: dec}
}

func (s *eventStream) Next() bool {
	for len(s.pending) == 0 {
		if s.ended || s.err != nil {
			return false
		}
		event, data, err := s.readEvent()
		if errors.Is(err, io.EOF) {
			err = fmt.Errorf("the stream ended before the turn did: %w", io.ErrUnexpectedEOF)
		}
		if err == nil {
			s.pending, s.ended, err = s.dec.decode(event, data)
			var refused *APIError
			if errors.As(err, &refused) {
				// The message can be a part of data that ends inside the key.
				_, _, err = s.dec.decode(event, []byte(hideKey(string(data), s.sent)))
			}
		}
		if err != nil {
			s.err = err
			return false
		}
	}
	s.cur, s.pending = s.pending[0], s.pending[1:]
	return true
}

func (s *eventStream) Event() Event { return s.cur }

func (s *eventStream) Err() error { return s.err }

func (s *eventStream) Close() error {
	s.closeOnce.Do(func() { s.closeErr = s.body.Close() })
	return s.closeErr
}

// readEvent reads the next server-sent event. It skips comments, which OpenRouter sends
// to keep the connection open, and the id and retry fields. A line that EOF cuts off is
// lost, as the SSE standard says, but an event whose lines are whole counts at EOF too:
// some servers send no blank line after data: [DONE].
func (s *eventStream) readEvent() (event string, data []byte, err error) {
	hasData := false
	for {
		line, err := s.lines.ReadBytes('\n')
		if err != nil {
			if len(line) == 0 && (hasData || event != "") {
				return event, data, nil
			}
			return "", nil, err
		}
		line = bytes.TrimRight(line, "\r\n")
		if len(line) == 0 {
			if hasData || event != "" {
				return event, data, nil
			}
			continue
		}
		if line[0] == ':' {
			continue
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			event = string(value)
		case "data":
			if hasData {
				data = append(data, '\n')
			}
			data = append(data, value...)
			hasData = true
		}
	}
}

// responseHeaderTimeout bounds the wait for a server to start its answer. A local model
// may first have to load, which can take minutes on a laptop.
const responseHeaderTimeout = 5 * time.Minute

// httpClient sends every model request. It has no overall timeout, which would cut a
// long stream: the request context bounds a turn. It follows no redirect, so an API key
// never goes to a host other than the configured one.
var httpClient = sync.OnceValue(func() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = responseHeaderTimeout
	return &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
})

// postStream sends body as JSON and returns the response once the server has started
// an event stream. Any other answer becomes an *APIError.
func postStream(ctx context.Context, url string, header http.Header, body any) (*http.Response, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode the request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("build the request: %w", err)
	}
	req.Header = header
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		return nil, apiErrorFrom(resp)
	}
	// OpenAI names no type on a ChatGPT plan. Without a type, an answer that is no stream fails
	// later, because it has no end.
	if mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mediaType != "" && mediaType != "text/event-stream" {
		resp.Body.Close()
		return nil, &APIError{
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("the server answered with %q, not an event stream: check the base URL", mediaType),
		}
	}
	return resp, nil
}

// minHiddenKey is the length from which hideKey replaces a key. A shorter one is a word that a
// user typed for a local server without keys, and can be a part of any message.
const minHiddenKey = 8

// hideKey replaces the API key or the token that the headers sent hold. A server can repeat it
// in an error, which goes to the log, to the database and to the API.
func hideKey(text string, sent http.Header) string {
	for _, name := range []string{"Authorization", "X-Api-Key", "Api-Key"} {
		if key := strings.TrimPrefix(sent.Get(name), "Bearer "); len(key) >= minHiddenKey {
			text = strings.ReplaceAll(text, key, "[API key]")
		}
	}
	return text
}

// maxErrorBody bounds how much of an error response apiErrorFrom reads.
const maxErrorBody = 64 << 10

// apiErrorFrom reads the error that a non-2xx response carries. Anthropic, OpenAI and
// the OpenAI-compatible servers put a message in error.message; some local servers
// send error as a string.
func apiErrorFrom(resp *http.Response) *APIError {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	body := []byte(hideKey(string(data), resp.Request.Header))
	var coded struct {
		Error json.RawMessage `json:"error"`
	}
	_ = json.Unmarshal(body, &coded)
	detail := readable[responsesError](coded.Error)
	apiErr := &APIError{
		StatusCode: resp.StatusCode, Message: errorMessage(body), RetryAfter: retryAfter(resp.Header.Get("Retry-After")),
		Code: readable[string](detail.Code), Param: detail.Param, RequestID: hideKey(resp.Header.Get("X-Request-Id"), resp.Request.Header),
	}
	if apiErr.Message == "" {
		apiErr.Message = http.StatusText(resp.StatusCode)
	}
	return apiErr
}

// retryAfter reads a Retry-After header: a number of seconds, or a time. Without one that it
// can read, it returns 0.
func retryAfter(header string) time.Duration {
	if seconds, err := strconv.ParseUint(header, 10, 31); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(header); err == nil {
		return max(time.Until(at), 0)
	}
	return 0
}

// errorMessage returns the message of an error body: {"error": {"message": ...}},
// {"error": "..."}, {"message": ...}, {"detail": "..."}, or else the body's text, cut to 300
// bytes.
func errorMessage(body []byte) string {
	var parsed struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Detail  json.RawMessage `json:"detail"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		var nested struct {
			Message string `json:"message"`
		}
		var text string
		switch {
		case json.Unmarshal(parsed.Error, &nested) == nil && nested.Message != "":
			return nested.Message
		case json.Unmarshal(parsed.Error, &text) == nil && text != "":
			return text
		case parsed.Message != "":
			return parsed.Message
		case json.Unmarshal(parsed.Detail, &text) == nil && text != "":
			return text
		}
	}
	text := strings.TrimSpace(string(body))
	if len(text) > 300 {
		end := 300
		for end > 0 && !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[:end]
	}
	return text
}
