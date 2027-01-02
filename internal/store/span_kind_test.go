package store_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/aryanvijaywargia/continua/internal/store"
)

// Ingest accepts ten span types, and the reads used to return five kinds: an embedding
// span with tokens and cost read back as CUSTOM (#382).
func TestSpanKind(t *testing.T) {
	for spanType, want := range map[string]string{
		"llm": "LLM", "tool": "TOOL", "chain": "CHAIN", "agent": "AGENT",
		"retrieval": "RETRIEVAL", "embedding": "EMBEDDING", "generation": "GENERATION",
		"evaluator": "EVALUATOR", "guardrail": "GUARDRAIL",
		"default": "CUSTOM", "workflow": "CUSTOM", "": "CUSTOM",
	} {
		assert.Equal(t, want, store.SpanKind(spanType), spanType)
	}
}
