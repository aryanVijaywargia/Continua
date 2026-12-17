// Package tools is the registry of API operations that the AI surfaces call as tools:
// `continua tools`, and later the MCP server and the in-app agent. An operation of
// contracts/openapi/openapi.yaml becomes a tool when it carries x-continua-tool;
// tools/toolgen writes Registry from the bundled spec (make generate).
//
// A tool call runs in-process: Dispatcher builds an HTTP request from the arguments
// and serves it with the API router, for one project, with no listener. The answer
// is then shaped for a model: capped at the tool's MaxResultBytes, with a url deep
// link on each trace, span, session and engine run, and payload text in an untrusted envelope.
// content_trust says of the whole result that a traced program wrote it.
package tools

import (
	"encoding/json"
	"slices"
	"strings"
)

// Tool is one tagged API operation.
type Tool struct {
	// Name, Description, ReadOnly and MaxResultBytes come from x-continua-tool.
	Name        string
	Description string
	// ReadOnly reports that a call changes nothing.
	ReadOnly bool
	// MaxResultBytes caps the size of a shaped result.
	MaxResultBytes int

	Method string
	// Path is the operation's path template, such as /api/traces/{id}.
	Path string
	// PathParams, QueryParams and BodyParams name the arguments that go into the path,
	// the query string and the JSON body. Every argument is one of them.
	PathParams  []string
	QueryParams []string
	BodyParams  []string
	// Fixed are the query arguments that the tool always sends, and no input
	// (x-continua-tool-value).
	Fixed map[string]string
	// InputSchema is the JSON Schema of the arguments: one object.
	InputSchema json.RawMessage
	// Paging is how the tool pages through a list: "offset" when it takes limit and
	// offset, "cursor" when it takes limit and after or cursor, else empty.
	Paging string

	// PayloadInputs are the arguments that read payload text.
	PayloadInputs []PayloadInput

	// Entities are the traces, spans, sessions and engine runs of an answer, which get a url.
	Entities []Entity
	// Untrusted are the fields of an answer that hold ingested payloads.
	Untrusted []UntrustedField
}

// PayloadInput is an argument that reads payload text, such as a pattern to search for
// (x-continua-payload-free). A caller that may not read payloads could work out the text
// from the answers, so it may use the values in Free only.
type PayloadInput struct {
	Name string
	// Free are the values of the argument, an array, that read no payload text. With none,
	// such a caller cannot use the argument.
	Free []string
}

// Entity locates the objects of one kind in an answer.
type Entity struct {
	// Kind is "trace", "span", "session" or "run" (x-continua-entity).
	Kind string
	// Path is the property names from the answer's root to the objects; "*" stands for
	// each item of an array. An empty path is the root.
	Path []string
}

// UntrustedField locates a payload field of an answer (x-continua-untrusted).
type UntrustedField struct {
	// Source names the payload, such as span.output.
	Source string
	// Path leads to the field, as Entity.Path does.
	Path []string
}

// isError reports error text, such as span.error_message, and not a payload.
func (u *UntrustedField) isError() bool {
	return strings.HasSuffix(u.Source, ".error") || strings.HasSuffix(u.Source, ".error_message")
}

// Lookup returns the tool named name.
func Lookup(name string) (*Tool, bool) {
	i := slices.IndexFunc(Registry, func(t Tool) bool { return t.Name == name })
	if i < 0 {
		return nil, false
	}
	return &Registry[i], true
}

// takes reports whether arg is one of the tool's arguments.
func (t *Tool) takes(arg string) bool {
	return slices.Contains(t.PathParams, arg) || slices.Contains(t.QueryParams, arg) || slices.Contains(t.BodyParams, arg)
}
