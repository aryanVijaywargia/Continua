package redact_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/aryanvijaywargia/continua/internal/ai/redact"
)

// BenchmarkRedact measures a payload of chat messages, as JSON and as plain text. find
// redacts each payload of a trace in full.
func BenchmarkRedact(b *testing.B) {
	const message = `The user ann@example.com asked for order 4411, so the agent calls lookup_order with {"id": 4411} at 2026-12-01T09:00:00Z.\nNext step: https://api.example.com/v1/orders?id=4411 answers 200. `
	for _, size := range []int{64 << 10, 1 << 20} {
		text := strings.Repeat(message, size/len(message))
		var items []string
		for part := range strings.SplitSeq(text, `\n`) {
			items = append(items, fmt.Sprintf(`{"role":"user","tokens":12,"content":%q}`, part))
		}
		for name, doc := range map[string]string{"text": text, "json": "[" + strings.Join(items, ",") + "]"} {
			b.Run(fmt.Sprintf("%s/%dKB", name, size>>10), func(b *testing.B) {
				b.SetBytes(int64(len(doc)))
				for b.Loop() {
					redact.New().Redact(doc)
				}
			})
		}
	}
}
