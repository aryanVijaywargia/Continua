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
)

// ErrUnknownTool reports a call of a name that no tool has.
var ErrUnknownTool = errors.New("no tool has this name")

// ErrInvalidArguments reports arguments that do not fit the tool's input.
var ErrInvalidArguments = errors.New("invalid tool arguments")

// ResponseError is an API answer outside 2xx to a tool call.
type ResponseError struct {
	Status int
	// Body is the API's answer, such as {"code":"not_found","message":"Trace not found"}.
	Body []byte
}

func (e *ResponseError) Error() string {
	return fmt.Sprintf("the API answered %d: %s", e.Status, bytes.TrimSpace(e.Body))
}

// The arguments of a paged tool that a call knows by name.
const (
	limitArg  = "limit"
	offsetArg = "offset"
)

// cursorArgs are the arguments that resume a cursor-paged tool after a page.
var cursorArgs = []string{"after", "cursor"}

// Dispatcher calls tools on the API router, in-process.
type Dispatcher struct {
	router http.Handler
}

// NewDispatcher returns a Dispatcher that serves each call with router: the handler
// that api.NewRouter or api.NewInProcessRouter returns.
func NewDispatcher(router http.Handler) *Dispatcher {
	return &Dispatcher{router: router}
}

// Call runs the tool named name with args, a JSON object, in the project projectID,
// and returns the shaped result. The project comes from the caller and never from
// args: the request names it with project_id, as an API client does, and the router's
// project middleware puts it in the request context. No tool takes project_id.
//
// A result over the tool's MaxResultBytes is cut and gets "truncated": true. When the
// cut page of an offset-paged tool lost items, next_offset is the offset of the first
// one. A cursor cannot resume inside a page, so a cursor-paged tool is called again
// with the limit that fits, and the API's own next_cursor resumes after the last item.
func (d *Dispatcher) Call(ctx context.Context, projectID uuid.UUID, name string, args json.RawMessage) (json.RawMessage, error) {
	tool, ok := Lookup(name)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownTool, name)
	}
	input, err := tool.arguments(args)
	if err != nil {
		return nil, err
	}
	cursorPaged := tool.takes(limitArg) && slices.ContainsFunc(cursorArgs, tool.takes)
	shrunk := false
	for {
		body, err := d.serve(ctx, tool, projectID, input)
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", name, err)
		}
		root, err := decorate(tool, projectID, body)
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", name, err)
		}
		limit := tool.MaxResultBytes
		if shrunk {
			// This page fits the cap, but its result adds "truncated".
			limit -= truncationRoom
		}
		page, cut, err := fit(root, limit)
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", name, err)
		}
		if page >= 0 && cursorPaged {
			input[limitArg] = json.RawMessage(strconv.Itoa(page))
			shrunk = true
			continue
		}
		if cut || shrunk {
			root["truncated"] = true
		}
		if page >= 0 && tool.takes(offsetArg) {
			offset := 0
			if raw, ok := input[offsetArg]; ok {
				if offset, err = intArg(raw); err != nil {
					return nil, fmt.Errorf("tool %s: argument %s: %w", name, offsetArg, err)
				}
			}
			root["next_offset"] = offset + page
		}
		return encode(root)
	}
}

// arguments decodes args, a JSON object, and checks its names against the tool's
// input: each must be an argument of the tool, and each path parameter must be there.
// The API checks the values.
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
// an array, none for null.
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
