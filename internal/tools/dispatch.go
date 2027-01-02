package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/ai/redact"
)

// ErrUnknownTool reports a call of a name that no tool has.
var ErrUnknownTool = errors.New("no tool has this name")

// ErrInvalidArguments reports arguments that do not fit the tool's input.
var ErrInvalidArguments = errors.New("invalid tool arguments")

// ErrWriteTool reports a call of a tool that is not read-only, on a Dispatcher that
// does not allow writes.
var ErrWriteTool = errors.New("the tool is not read-only, and writes are not allowed")

// ResponseError is an API answer outside 2xx to a tool call.
type ResponseError struct {
	Status int
	// Body is the API's answer, such as {"code":"not_found","message":"Trace not found"}.
	Body []byte
}

func (e *ResponseError) Error() string {
	return fmt.Sprintf("the API answered %d: %s", e.Status, bytes.TrimSpace(e.Body))
}

// The values of Tool.Paging, and the arguments of a paged tool that a call sets.
const (
	pagingOffset = "offset"
	pagingCursor = "cursor"
	limitArg     = "limit"
	offsetArg    = "offset"
)

// Dispatcher calls tools on the API router, in-process.
type Dispatcher struct {
	router      http.Handler
	allowWrites bool
	// maxResultBytes caps each result under its tool's own cap; 0 means no such cap.
	maxResultBytes int
	linkBase       string
	redact         func(string) string
	omitPayloads   bool
	only           TraceFilter
}

// Option configures a Dispatcher.
type Option func(*Dispatcher)

// AllowWrites lets a Dispatcher call tools that are not read-only.
func AllowWrites() Option {
	return func(d *Dispatcher) { d.allowWrites = true }
}

// CapResults caps each result at n bytes where the tool's MaxResultBytes is larger, for a
// model with a small context window.
func CapResults(n int) Option {
	return func(d *Dispatcher) { d.maxResultBytes = n }
}

// LinkBase makes each url absolute: base, such as http://localhost:8080, goes before
// its path.
func LinkBase(base string) Option {
	return func(d *Dispatcher) { d.linkBase = base }
}

// Redact passes each answer, a JSON document, through clean before it is shaped, so
// that no cut splits a secret and no url holds one. The API handlers that cut, mark or
// search text get clean too (redact.NewContext) and use it before they do.
func Redact(clean func(string) string) Option {
	return func(d *Dispatcher) { d.redact = clean }
}

// OmitPayloads leaves every untrusted field out of the results, except error text,
// which it cuts to 160 characters. A result lists the sources that it left out in
// omitted_payloads.
func OmitPayloads() Option {
	return func(d *Dispatcher) { d.omitPayloads = true }
}

// NewDispatcher returns a Dispatcher that serves each call with router: the handler
// that api.NewRouter or api.NewInProcessRouter returns. It calls read-only tools only,
// unless an option is AllowWrites.
func NewDispatcher(router http.Handler, opts ...Option) *Dispatcher {
	d := &Dispatcher{router: router}
	for _, opt := range opts {
		opt(d)
	}
	return d
}

// Call runs the tool named name with args, a JSON object, in the project projectID,
// and returns the shaped result. The project comes from the caller and never from
// args: the request names it with project_id, as an API client does, and the router's
// project middleware puts it in the request context. No tool takes project_id.
//
// A result over the tool's MaxResultBytes, or over the cap that CapResults sets, is cut
// and gets "truncated": true; a result that cannot be cut to fit is an error. When the
// cut page of an offset-paged tool lost items, next_offset is the offset of the first
// one, counted in items. A cursor cannot resume inside a page, so a cursor-paged tool is
// called again with a smaller limit until its page fits, and the API's own next_cursor
// resumes after that page. The next_offset of a window of text is the first character
// that the cut window lacks.
func (d *Dispatcher) Call(ctx context.Context, projectID uuid.UUID, name string, args json.RawMessage) (json.RawMessage, error) {
	tool, ok := Lookup(name)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownTool, name)
	}
	return d.call(ctx, tool, projectID, args)
}

func (d *Dispatcher) call(ctx context.Context, tool *Tool, projectID uuid.UUID, args json.RawMessage) (json.RawMessage, error) {
	name := tool.Name
	if !tool.ReadOnly && !d.allowWrites {
		return nil, fmt.Errorf("%w: %s", ErrWriteTool, name)
	}
	input, err := tool.arguments(args)
	if err != nil {
		return nil, err
	}
	if err := d.only.narrow(name, input); err != nil {
		return nil, err
	}
	// asked is the last limit that the call itself set, 0 at first.
	asked := 0
	for {
		body, err := d.serve(ctx, tool, projectID, input)
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", name, err)
		}
		root, err := d.decorate(tool, projectID, body)
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", name, err)
		}
		limit := tool.MaxResultBytes
		if d.maxResultBytes > 0 {
			limit = min(limit, d.maxResultBytes)
		}
		if asked > 0 {
			// This page may fit the cap, but its result adds "truncated".
			limit -= truncationRoom
		}
		window, isWindow := windowText(root)
		page, cut, err := fit(root, limit)
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", name, err)
		}
		if cut && isWindow {
			if err := d.resumeWindow(root, window); err != nil {
				return nil, fmt.Errorf("tool %s: %w", name, err)
			}
		}
		if page >= 0 && tool.Paging == pagingCursor {
			if asked == 1 {
				return nil, fmt.Errorf("tool %s: the API returned more items than the limit, and next_cursor would skip those that do not fit", name)
			}
			// The items of a smaller page can be others, and larger: the API may pick a
			// page in one order and return it in another. Halving ends at one item.
			if asked > 0 {
				page = max(1, min(page, asked/2))
			}
			asked = page
			input[limitArg] = json.RawMessage(strconv.Itoa(page))
			continue
		}
		if cut || asked > 0 {
			root["truncated"] = true
		}
		if page >= 0 && tool.Paging == pagingOffset {
			offset := 0
			if raw, ok := input[offsetArg]; ok {
				if offset, err = intArg(raw); err != nil {
					return nil, fmt.Errorf("tool %s: argument %s: %w", name, offsetArg, err)
				}
			}
			// The API reads a negative offset as 0.
			root["next_offset"] = max(offset, 0) + page
		}
		return encode(root)
	}
}

// arguments decodes args, a JSON object, and checks its names against the tool's
// input: each must be an argument of the tool, and each path parameter must be there.
// A null argument counts as absent. The API checks the values.
func (t *Tool) arguments(args json.RawMessage) (map[string]json.RawMessage, error) {
	var input map[string]json.RawMessage
	if len(bytes.TrimSpace(args)) > 0 {
		if err := json.Unmarshal(args, &input); err != nil {
			return nil, fmt.Errorf("%w: the arguments are not a JSON object: %w", ErrInvalidArguments, err)
		}
	}
	if input == nil {
		input = map[string]json.RawMessage{}
	}
	for _, name := range slices.Sorted(maps.Keys(input)) {
		if !t.takes(name) {
			return nil, fmt.Errorf("%w: %s takes no argument %q", ErrInvalidArguments, t.Name, name)
		}
	}
	maps.DeleteFunc(input, func(_ string, value json.RawMessage) bool { return string(value) == "null" })
	for _, name := range t.PathParams {
		if _, ok := input[name]; !ok {
			return nil, fmt.Errorf("%w: %s needs the argument %q", ErrInvalidArguments, t.Name, name)
		}
	}
	return input, nil
}

// serve sends the tool's request for input to the router and returns a 2xx answer.
func (d *Dispatcher) serve(ctx context.Context, t *Tool, projectID uuid.UUID, input map[string]json.RawMessage) ([]byte, error) {
	path := t.Path
	for _, name := range t.PathParams {
		value, err := scalarArg(input[name])
		if err != nil {
			return nil, fmt.Errorf("%w: argument %s: %w", ErrInvalidArguments, name, err)
		}
		path = strings.Replace(path, "{"+name+"}", url.PathEscape(value), 1)
	}
	query := url.Values{}
	for _, name := range t.QueryParams {
		if raw, ok := input[name]; ok {
			values, err := queryArg(raw)
			if err != nil {
				return nil, fmt.Errorf("%w: argument %s: %w", ErrInvalidArguments, name, err)
			}
			query[name] = values
		}
	}
	for name, value := range t.Fixed {
		query.Set(name, value)
	}
	query.Set("project_id", projectID.String())

	var body io.Reader
	if len(t.BodyParams) > 0 {
		fields := map[string]json.RawMessage{}
		for _, name := range t.BodyParams {
			if raw, ok := input[name]; ok {
				fields[name] = raw
			}
		}
		encoded, err := json.Marshal(fields)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidArguments, err)
		}
		body = bytes.NewReader(encoded)
	}
	if d.redact != nil {
		ctx = redact.NewContext(ctx, d.redact)
	}
	// The loopback host passes the router's Host check, as a local client does.
	req, err := http.NewRequestWithContext(ctx, t.Method, "http://localhost"+path+"?"+query.Encode(), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	d.router.ServeHTTP(rec, req)
	if rec.Code < 200 || rec.Code > 299 {
		return nil, &ResponseError{Status: rec.Code, Body: rec.Body.Bytes()}
	}
	return rec.Body.Bytes(), nil
}

// queryArg returns the query values of an argument: one for a scalar, one per item for
// an array.
func queryArg(raw json.RawMessage) ([]string, error) {
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil {
		value, err := scalarArg(raw)
		return []string{value}, err
	}
	values := make([]string, len(list))
	for i, item := range list {
		var err error
		if values[i], err = scalarArg(item); err != nil {
			return nil, err
		}
	}
	return values, nil
}

// scalarArg returns the text of a JSON string, number or boolean.
func scalarArg(raw json.RawMessage) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "", err
	}
	switch x := v.(type) {
	case string:
		return x, nil
	case json.Number:
		return x.String(), nil
	case bool:
		return strconv.FormatBool(x), nil
	}
	return "", fmt.Errorf("want a string, number or boolean, not %s", raw)
}

func intArg(raw json.RawMessage) (int, error) {
	text, err := scalarArg(raw)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(text)
}
