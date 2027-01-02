package otlp

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/aryanvijaywargia/continua/internal/ingest"
)

// Attributes of the Langfuse and LangSmith SDKs, which both export OpenTelemetry spans.
// Their names come from langfuse 5.3.0 (langfuse/_client/attributes.py) and langsmith
// 0.18.2 (langsmith/_internal/otel/_otel_exporter.py). Each is read only when the standard
// attributes leave the field open, except where noted. Both SDKs also send standard ones,
// such as session.id and gen_ai.request.model.
const (
	// An older Langfuse SDK sent these in place of session.id and user.id.
	attrLangfuseSessionID     = "langfuse.session.id"
	attrLangfuseUserID        = "langfuse.user.id"
	attrLangfuseTraceName     = "langfuse.trace.name"
	attrLangfuseTags          = "langfuse.trace.tags"
	attrLangfuseEnvironment   = "langfuse.environment"
	attrLangfuseRelease       = "langfuse.release"
	attrLangfuseType          = "langfuse.observation.type"
	attrLangfuseLevel         = "langfuse.observation.level"
	attrLangfuseStatusMessage = "langfuse.observation.status_message"
	attrLangfuseInput         = "langfuse.observation.input"
	attrLangfuseOutput        = "langfuse.observation.output"
	attrLangfuseModel         = "langfuse.observation.model.name"
	attrLangfuseUsage         = "langfuse.observation.usage_details"
	attrLangfuseCost          = "langfuse.observation.cost_details"

	// LangSmith names a thread in the metadata of a run. Its langsmith.trace.session_id and
	// session_name are the tracing project, not a conversation, so they stay in metadata.
	attrLangSmithKind           = "langsmith.span.kind"
	attrLangSmithSessionID      = "langsmith.metadata.session_id"
	attrLangSmithThreadID       = "langsmith.metadata.thread_id"
	attrLangSmithConversationID = "langsmith.metadata.conversation_id"
	attrLangSmithUserID         = "langsmith.metadata.user_id"

	// Costs in US dollars: a de facto name of several instrumentations, and OpenInference.
	attrGenAICost = "gen_ai.usage.cost"
	attrOICost    = "llm.cost.total"

	// attrContinuaEventType makes a span event a Continua event type, such as decision. The
	// name of an event does not: an event named "wait" of another producer is a log line.
	attrContinuaEventType = "continua.event.type"
)

// spanTypeByVendorKind maps langfuse.observation.type and langsmith.span.kind onto Continua
// span types. A prompt or a parser of LangSmith formats text and calls no model.
var spanTypeByVendorKind = map[string]string{
	"agent":      "agent",
	"chain":      "chain",
	"embedding":  "embedding",
	"evaluator":  "evaluator",
	"generation": "llm",
	"guardrail":  "guardrail",
	"llm":        "llm",
	"parser":     "default",
	"prompt":     "default",
	"retriever":  "retrieval",
	"tool":       "tool",
}

// langfuseLevels are the values of langfuse.observation.level, which are the span levels of
// Continua in upper case.
var langfuseLevels = []string{"DEBUG", "DEFAULT", "WARNING", "ERROR"}

// spanLevel reads the Langfuse level, or returns nil.
func spanLevel(attrs map[string]any) *string {
	level := strings.ToUpper(stringAttr(attrs, attrLangfuseLevel))
	if !slices.Contains(langfuseLevels, level) {
		return nil
	}
	level = strings.ToLower(level)
	return &level
}

// langfuseUsage returns the token counts of langfuse.observation.usage_details, a JSON object
// whose keys are those of Langfuse or of the response of the model provider. The LangChain
// handler of Langfuse takes the cached and the reasoning tokens out of input and output, into
// keys such as input_cache_read and output_reasoning. They are added here, as every other
// source counts them. Those of Anthropic, such as cache_read_input_tokens, are no part of
// input either.
func langfuseUsage(attrs map[string]any) (input, output, total *int64) {
	details := jsonObjectAttr(attrs, attrLangfuseUsage)
	input = tokenCount(details, "input", "input_tokens", "prompt_tokens")
	output = tokenCount(details, "output", "output_tokens", "completion_tokens")
	total = tokenCount(details, "total", "total_tokens")
	if input != nil && output != nil && total != nil && *input+*output == *total {
		return input, output, total
	}
	return addParts(details, "input", input, "input_", "cached_modality_", "cache_read_input", "cache_creation_input"), addParts(details, "output", output, "output_"), total
}

// addParts adds the parts of the count under key to it: the counts whose keys start with one
// of prefixes, such as input_cache_read. A key with priority repeats the tokens of the others,
// and input_tokens is another name of the count.
func addParts(details map[string]any, key string, count *int64, prefixes ...string) *int64 {
	if tokenCount(details, key) == nil {
		return count
	}
	sum := *count
	for name := range details {
		isPart := slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) })
		if isPart && name != key+"_tokens" && !strings.Contains(name, "priority") {
			if part := tokenCount(details, name); part != nil {
				sum = min(sum+*part, ingest.MaxTokenCount)
			}
		}
	}
	return &sum
}

// spanCost returns the cost of a span in US dollars. langfuse.observation.cost_details is a
// JSON object with a total, or with the parts of one. A value out of the range of a cost
// reads as absent.
func spanCost(attrs map[string]any) *float64 {
	details := jsonObjectAttr(attrs, attrLangfuseCost)
	for _, value := range []any{attrs[attrGenAICost], attrs[attrOICost], details["total"]} {
		if cost, ok := number(value); ok && validCost(cost) {
			return &cost
		}
	}
	var sum float64
	for _, value := range details {
		cost, ok := number(value)
		if !ok {
			return nil
		}
		sum += cost
	}
	if len(details) == 0 || !validCost(sum) {
		return nil
	}
	return &sum
}

func validCost(cost float64) bool { return cost >= 0 && cost <= ingest.MaxSpanCost }

// number reads an attribute that is a number, also when its producer sent it as text.
func number(value any) (float64, bool) {
	switch value := value.(type) {
	case float64:
		return value, true
	case int64:
		return float64(value), true
	case string:
		parsed, err := strconv.ParseFloat(value, 64)
		return parsed, err == nil && !math.IsNaN(parsed)
	default:
		return 0, false
	}
}

// jsonObjectAttr reads an attribute that holds a JSON object as text. Its integers are int64
// and its other numbers float64, as in an attribute of OTLP. Any other text reads as empty.
func jsonObjectAttr(attrs map[string]any, key string) map[string]any {
	object, ok := decodeJSONText(attrs[key]).(map[string]any)
	if !ok {
		return nil
	}
	for name, value := range object {
		if value, ok := value.(json.Number); ok {
			if integer, err := value.Int64(); err == nil {
				object[name] = integer
			} else if float, err := value.Float64(); err == nil {
				object[name] = float
			}
		}
	}
	return object
}

// stringsAttr reads an attribute that is a list of text, and leaves other items out.
func stringsAttr(attrs map[string]any, key string) []string {
	items, _ := attrs[key].([]any)
	var out []string
	for _, item := range items {
		if text, ok := item.(string); ok && text != "" {
			out = append(out, text)
		}
	}
	return out
}

// boundedID returns the first id that is not empty and not over the limit. A session or a user
// from a fallback attribute must not reject the trace.
func boundedID(ids ...string) string {
	for _, id := range ids {
		if id != "" && len(id) <= ingest.MaxIdentityBytes {
			return id
		}
	}
	return ""
}
