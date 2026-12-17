// Package llm is how Continua talks to a language model. A Provider streams one model
// turn: text deltas, tool calls and usage. Two adapters implement it: the Anthropic
// Messages API (anthropic.go) and the OpenAI Chat Completions API (openai.go), which
// covers OpenAI, OpenRouter, Ollama, llama.cpp server and LM Studio.
//
// Both adapters are written by hand on net/http. The official SDKs were measured for
// #620: anthropic-sdk-go v1.84.0 adds 13.4 MB to the continua binary, and every
// openai-go v3 release since v3.75.0 needs Go 1.26, where this module is on Go 1.25. The
// two APIs need about 300 lines each, and the plain client also reaches a model server
// on the LAN over http.
//
// No type of either API leaves this package.
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Provider streams model turns from one model.
type Provider interface {
	// Stream sends req and returns the model's turn as a stream of events. An error
	// before the turn starts, such as a rejected key or an unknown model, is returned
	// here as an *APIError; an error during the turn ends the stream (Stream.Err).
	Stream(ctx context.Context, req *Request) (Stream, error)
	// Capabilities reports what the model can do.
	Capabilities() Caps
}

// Stream is one model turn. Read it with Next and Event until Next returns false, then
// check Err. The last event of a turn that ends normally is EventDone. Close releases
// the connection; it is safe to call more than once.
type Stream interface {
	Next() bool
	Event() Event
	Err() error
	Close() error
}

// Caps describes what a model can do.
type Caps struct {
	// Tools reports that the model calls tools.
	Tools bool
	// ParallelTools reports that the model makes more than one tool call in a turn.
	ParallelTools bool
	// ContextWindow is the number of input tokens the model reads.
	ContextWindow int
	// Cache reports that the provider caches a repeated prompt prefix.
	Cache bool
}

// Request is one model turn's input.
type Request struct {
	System   string
	Messages []Message
	// Tools are the tools the model may call. The model is never forced to call one.
	Tools []Tool
	// NoToolCalls asks for an answer in text. Set it, and keep Tools, for a turn without
	// tools in a conversation that used them: the Anthropic API refuses tool results in a
	// request without tools, and the tools are part of the cached prefix.
	NoToolCalls bool
	// MaxTokens bounds the turn's output. Zero means the adapter's default,
	// DefaultMaxTokens.
	MaxTokens int
}

// DefaultMaxTokens is the output bound of a Request without MaxTokens.
const DefaultMaxTokens = 16000

// Tool is a tool the model may call.
type Tool struct {
	Name        string
	Description string
	// InputSchema is the JSON Schema of the tool's arguments: an object schema.
	InputSchema json.RawMessage
}

// Role is the author of a message.
type Role string

// The roles of a conversation.
const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// Message is one message of a conversation. A user message holds Text and ToolResult
// parts; an assistant message holds Text, ToolCall and Reasoning parts, in the order
// the model wrote them.
type Message struct {
	Role  Role
	Parts []Part
}

// Part is one part of a message: Text, ToolCall, ToolResult or Reasoning.
type Part interface {
	isPart()
}

// Text is text that the user or the model wrote.
type Text struct {
	Text string
}

// ToolCall is one tool call that the model made.
type ToolCall struct {
	ID   string
	Name string
	// Input is the call's arguments as the model wrote them: a JSON object from a
	// capable model, but a small local model can write invalid JSON.
	Input json.RawMessage
}

// ToolResult answers the ToolCall with the ID CallID.
type ToolResult struct {
	CallID  string
	Content string
	// IsError marks a failed call. The Chat Completions API has no such flag, so only
	// Content tells an OpenAI-compatible model that the call failed.
	IsError bool
}

// Reasoning is the provider's record of the model's reasoning, such as an Anthropic
// thinking block with its signature. Only the provider that wrote it reads it: send it
// back unchanged, in the assistant message it came in. Other providers skip it.
type Reasoning struct {
	Data json.RawMessage
}

func (Text) isPart()       {}
func (ToolCall) isPart()   {}
func (ToolResult) isPart() {}
func (Reasoning) isPart()  {}

// EventType names what an Event carries.
type EventType int

// The event types of a Stream.
const (
	// EventText carries the next piece of the model's text in Text.
	EventText EventType = iota + 1
	// EventToolCall carries one complete tool call in ToolCall.
	EventToolCall
	// EventDone ends the turn. Turn holds the whole assistant message, the stop reason
	// and the usage.
	EventDone
)

// Event is one event of a Stream.
type Event struct {
	Type     EventType
	Text     string
	ToolCall ToolCall
	Turn     Turn
}

// Turn is a whole model turn.
type Turn struct {
	// Message is the assistant message to append to the conversation.
	Message Message
	Stop    StopReason
	Usage   Usage
}

// StopReason says why the model stopped. A reason this package does not map keeps the
// provider's own name.
type StopReason string

// The stop reasons that both APIs share.
const (
	// StopEnd is a finished answer.
	StopEnd StopReason = "end"
	// StopToolUse is a turn that made tool calls.
	StopToolUse StopReason = "tool_use"
	// StopMaxTokens is a turn cut at Request.MaxTokens.
	StopMaxTokens StopReason = "max_tokens"
	// StopRefusal is a turn that the provider's safety system stopped.
	StopRefusal StopReason = "refusal"
)

// Usage counts the tokens of a turn.
type Usage struct {
	// InputTokens counts every input token, the cached ones included.
	InputTokens int
	// CacheReadTokens and CacheWriteTokens are the input tokens read from and written
	// to the provider's prompt cache.
	CacheReadTokens  int
	CacheWriteTokens int
	OutputTokens     int
}

// APIError is an error that the model's API returned.
type APIError struct {
	// StatusCode is the HTTP status, or 0 for an error inside a stream.
	StatusCode int
	Message    string
	// RetryAfter is how long the server asks to wait, or 0.
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	if e.StatusCode == 0 {
		return "model API: " + e.Message
	}
	return fmt.Sprintf("model API: HTTP %d: %s", e.StatusCode, e.Message)
}

// API names the wire protocol of a provider.
type API string

// The two APIs this package speaks.
const (
	AnthropicMessages API = "anthropic"
	OpenAIChat        API = "openai"
)

// Spec describes a provider that Continua can use.
type Spec struct {
	Name string
	API  API
	// BaseURL is the default endpoint. An Anthropic base URL has no /v1; an OpenAI one
	// ends in /v1, as the providers' own SDKs write them.
	BaseURL string
	// KeyEnv is the environment variable that holds the provider's API key, or "" for
	// a local server, which needs none.
	KeyEnv string
	// EmbeddingModel is the provider's usual embedding model, or "" for none.
	EmbeddingModel string
	// Caps is what the provider's models can do before a test measures them. A local
	// server's model gets no tools until it passes the test.
	Caps Caps
}

var specs = []Spec{
	{Name: "anthropic", API: AnthropicMessages, BaseURL: "https://api.anthropic.com", KeyEnv: "ANTHROPIC_API_KEY",
		Caps: Caps{Tools: true, ParallelTools: true, ContextWindow: 200_000, Cache: true}},
	{Name: "openai", API: OpenAIChat, BaseURL: "https://api.openai.com/v1", KeyEnv: "OPENAI_API_KEY",
		EmbeddingModel: "text-embedding-3-small",
		Caps:           Caps{Tools: true, ParallelTools: true, ContextWindow: 128_000, Cache: true}},
	{Name: "openrouter", API: OpenAIChat, BaseURL: "https://openrouter.ai/api/v1", KeyEnv: "OPENROUTER_API_KEY",
		EmbeddingModel: "openai/text-embedding-3-small",
		Caps:           Caps{Tools: true, ParallelTools: true, ContextWindow: 128_000}},
	{Name: "ollama", API: OpenAIChat, BaseURL: "http://localhost:11434/v1", EmbeddingModel: "nomic-embed-text",
		Caps: Caps{ContextWindow: 8192}},
	{Name: "lmstudio", API: OpenAIChat, BaseURL: "http://localhost:1234/v1", Caps: Caps{ContextWindow: 8192}},
	{Name: "llamacpp", API: OpenAIChat, BaseURL: "http://localhost:8080/v1", Caps: Caps{ContextWindow: 8192}},
}

// ErrUnknownProvider reports a provider name that LookupSpec does not know.
var ErrUnknownProvider = errors.New("unknown model provider")

// LookupSpec returns the provider named name.
func LookupSpec(name string) (Spec, error) {
	for _, spec := range specs {
		if spec.Name == name {
			return spec, nil
		}
	}
	names := make([]string, len(specs))
	for i := range specs {
		names[i] = specs[i].Name
	}
	return Spec{}, fmt.Errorf("%w %q: want one of %s", ErrUnknownProvider, name, strings.Join(names, ", "))
}

// Embeds reports whether the provider has embedding models.
func (s *Spec) Embeds() bool { return s.API != AnthropicMessages }

// Specs returns the specs of the providers, in a fixed order.
func Specs() []Spec {
	return append([]Spec(nil), specs...)
}

// ParseBaseURL checks an endpoint URL: http or https, with a host.
func ParseBaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("base URL %q: %w", raw, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("base URL %q: want an http or https URL with a host", raw)
	}
	return u, nil
}

// Config selects a provider and a model.
type Config struct {
	// Provider is a name that LookupSpec knows.
	Provider string
	// BaseURL is the endpoint; "" means the provider's default.
	BaseURL string
	APIKey  string
	Model   string
	Caps    Caps
}

// New returns the provider that cfg selects.
func New(cfg *Config) (Provider, error) {
	spec, err := LookupSpec(cfg.Provider)
	if err != nil {
		return nil, err
	}
	if cfg.Model == "" {
		return nil, errors.New("no model is set")
	}
	c := *cfg
	if c.BaseURL == "" {
		c.BaseURL = spec.BaseURL
	}
	if _, err := ParseBaseURL(c.BaseURL); err != nil {
		return nil, err
	}
	c.BaseURL = strings.TrimSuffix(c.BaseURL, "/")
	if spec.API == AnthropicMessages {
		return &anthropicProvider{cfg: c}, nil
	}
	return &openAIProvider{cfg: c, completionTokens: spec.Name == "openai"}, nil
}
