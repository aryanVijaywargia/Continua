package shim

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"

	contract "github.com/aryanvijaywargia/continua/contracts/generated/go"
	"github.com/aryanvijaywargia/continua/internal/engine/calls"
)

// The JSON-RPC methods that the shim looks at.
const (
	methodInitialize   = "initialize"
	methodInitialized  = "notifications/initialized"
	methodToolsChanged = "notifications/tools/list_changed"
	methodCancelled    = "notifications/cancelled"
	methodListen       = "subscriptions/listen"
	methodToolsList    = "tools/list"
	methodToolsCall    = "tools/call"
)

// The JSON-RPC errors that the shim answers with.
const (
	codeParseError     = -32700
	codeInvalidRequest = -32600
	codeInvalidParams  = -32602
	codeInternalError  = -32603
)

// message is one line of the MCP stdio transport and what the shim needs to know of it.
// The shim sends on the line, never a new encoding of it.
type message struct {
	// line is the message as it came, with its newline.
	line []byte
	// jsonrpc is whether the message has that field, as each one of JSON-RPC does. Another
	// line of an MCP server is text, such as its log.
	jsonrpc bool
	// method is "" for a response.
	method string
	// id is nil for a notification.
	id     json.RawMessage
	params json.RawMessage
	// result or rpcError is the outcome in a response.
	result, rpcError json.RawMessage
	// batch has the messages of a JSON-RPC batch, which MCP had until 2025-06-18.
	batch []message
}

// parseMessage reads a line. One that is no object has no fields, and an object that is not
// valid JSON only those of looseFields. The fields are in a map because their names are
// case-sensitive, unlike in a struct.
func parseMessage(line []byte) message {
	m := message{line: line}
	if m.isArray() {
		var batch []json.RawMessage
		if json.Unmarshal(line, &batch) == nil {
			for _, element := range batch {
				m.batch = append(m.batch, parseMessage(element))
			}
		}
		return m
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(line, &fields) != nil {
		fields = looseFields(line)
	}
	m.jsonrpc = fields["jsonrpc"] != nil
	_ = json.Unmarshal(fields["method"], &m.method)
	if id := fields["id"]; string(id) != "null" {
		m.id = id
	}
	m.params, m.result, m.rpcError = fields["params"], fields["result"], fields["error"]
	return m
}

// token is a string, a sign, or another word of JSON, or of what an MCP server writes for it.
var token = regexp.MustCompile(`(?s)"(?:[^"\\]|\\.)*"|[{}\[\]:]|[^\s{}\[\]:,"]+`)

// looseFields returns the fields jsonrpc, method and id of an object that is not valid JSON,
// because some MCP servers write NaN in a result. They say which call has its answer. The
// other fields stay out: a value that is not JSON cannot go to the journal. Text with an
// object in it has no fields.
func looseFields(line []byte) map[string]json.RawMessage {
	fields, depth := map[string]json.RawMessage{}, 0
	if !bytes.HasPrefix(bytes.TrimSpace(line), []byte("{")) {
		return fields
	}
	tokens := token.FindAll(line, -1)
	for i, t := range tokens {
		switch t[0] {
		case '{', '[':
			depth++
		case '}', ']':
			depth--
			if depth == 0 {
				return fields // what comes after the object is text
			}
		case ':':
			if depth != 1 || i == 0 || i+1 == len(tokens) || !json.Valid(tokens[i+1]) {
				continue
			}
			switch name := string(tokens[i-1]); name {
			case `"jsonrpc"`, `"method"`, `"id"`:
				fields[name[1:len(name)-1]] = tokens[i+1]
			}
		}
	}
	return fields
}

// fields returns the parameters of the message. It is empty when they are no object.
func (m *message) fields() map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(m.params, &fields)
	return fields
}

// initializedBy returns the client of an initialize request.
func (m *message) initializedBy() *contract.ClientInfo {
	var info *contract.ClientInfo
	_ = json.Unmarshal(m.fields()["clientInfo"], &info)
	return info
}

func (m *message) isRequest() bool {
	return m.method != "" && m.id != nil
}

func (m *message) isArray() bool {
	return bytes.HasPrefix(bytes.TrimSpace(m.line), []byte("["))
}

// isResponse reports whether the message answers a request. MCP clients take no answer
// without the field jsonrpc.
func (m *message) isResponse() bool {
	return m.jsonrpc && m.method == "" && m.id != nil
}

// idKey is the value of a request id as a map key. An upstream can write an id in another
// way than the agent: 1 as 1.0, or a string with other escapes.
func idKey(id json.RawMessage) string {
	var text string
	if json.Unmarshal(id, &text) == nil {
		return `"` + text
	}
	return calls.CanonicalNumber(string(id))
}

// cancelledKey is the idKey of the request that a notifications/cancelled names.
func (m *message) cancelledKey() string {
	var params struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	_ = json.Unmarshal(m.params, &params)
	return idKey(params.RequestID)
}

// requestMeta is the part of a request's _meta that the shim reads. From 2026-07-28 on,
// each request has the protocol version and the client there, and no initialize comes
// before it.
type requestMeta struct {
	ProtocolVersion string               `json:"io.modelcontextprotocol/protocolVersion"`
	ClientInfo      *contract.ClientInfo `json:"io.modelcontextprotocol/clientInfo"`
	Capabilities    json.RawMessage      `json:"io.modelcontextprotocol/clientCapabilities"`
	Traceparent     string               `json:"traceparent"`
	Tracestate      *string              `json:"tracestate"`
	Baggage         *string              `json:"baggage"`
	// ProgressToken is a string or a number, or nil when the client wants no progress.
	ProgressToken json.RawMessage `json:"progressToken"`
}

func (m *message) meta() requestMeta {
	var params struct {
		Meta requestMeta `json:"_meta"`
	}
	_ = json.Unmarshal(m.params, &params)
	return params.Meta
}

// traceContext returns the W3C trace context of a request, or nil.
func (m *requestMeta) traceContext() *contract.TraceContext {
	if m.Traceparent == "" && m.Baggage == nil {
		return nil
	}
	return &contract.TraceContext{Traceparent: m.Traceparent, Tracestate: m.Tracestate, Baggage: m.Baggage}
}

// response is a message that the shim makes itself: a response, or a message of a Compensator.
type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

type toolResult struct {
	ResultType string        `json:"resultType,omitempty"`
	Content    []textContent `json:"content"`
	IsError    bool          `json:"isError"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// resultLine answers the request id with a result that Continua recorded.
func resultLine(id, result json.RawMessage) []byte {
	return encodeLine(&response{JSONRPC: "2.0", ID: id, Result: result})
}

// withNote adds a text for the model to a tool result, first or last. A handle of a task and a question
// of the MCP server are no result yet, and stay as they are.
func withNote(result json.RawMessage, note string, first bool) json.RawMessage {
	var fields map[string]any
	dec := json.NewDecoder(bytes.NewReader(result))
	dec.UseNumber()
	if dec.Decode(&fields) != nil || fields == nil {
		return result // no tool result
	}
	if kind, ok := fields["resultType"]; ok && kind != "complete" {
		return result
	}
	content, _ := fields["content"].([]any)
	at := len(content)
	if first {
		at = 0
	}
	fields["content"] = slices.Insert(content, at, any(textContent{Type: "text", Text: note}))
	noted, err := json.Marshal(fields)
	if err != nil {
		return result
	}
	return noted
}

// withEditsNote returns the line of a response to a tools/call that begins with argumentsEdited: as
// the first content of a result, or in the message of an error. A line that is no response stays.
func (m *message) withEditsNote() []byte {
	var fields map[string]json.RawMessage
	if json.Unmarshal(m.line, &fields) != nil {
		return m.line
	}
	if m.result != nil {
		fields["result"] = withNote(m.result, argumentsEdited, true)
		return encodeFields(fields)
	}
	var e map[string]json.RawMessage
	var text string
	if json.Unmarshal(m.rpcError, &e) != nil || json.Unmarshal(e["message"], &text) != nil {
		return m.line
	}
	e["message"], _ = json.Marshal(argumentsEdited + " " + text) // a string encodes
	fields["error"] = bytes.TrimSpace(encodeFields(e))
	return encodeFields(fields)
}

// errorLine answers the request id with a JSON-RPC error.
func errorLine(id json.RawMessage, code int, text string) []byte {
	return encodeLine(&response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: text}})
}

// toolErrorLine answers a tools/call with a result that has isError. A model reads the
// text of it, and an agent does not stop at it as at a JSON-RPC error.
func toolErrorLine(id json.RawMessage, protocolVersion, text string) []byte {
	return encodeLine(&response{JSONRPC: "2.0", ID: id, Result: newToolError(protocolVersion, text)})
}

func newToolError(protocolVersion, text string) *toolResult {
	result := &toolResult{Content: []textContent{{Type: "text", Text: text}}, IsError: true}
	if protocolVersion != "" {
		// Each result of 2026-07-28 says whether it is the final one.
		result.ResultType = "complete"
	}
	return result
}

func encodeLine(r *response) []byte {
	var line bytes.Buffer
	enc := json.NewEncoder(&line)
	enc.SetEscapeHTML(false)
	// The parts are strings and JSON that a decoder read before.
	_ = enc.Encode(r)
	return line.Bytes()
}
