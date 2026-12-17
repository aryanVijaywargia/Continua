package store

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// PayloadStore holds the keyword index of payload text, which SpanSearch.InPayloads
// searches. The SQLite store implements it; the Postgres store does not.
type PayloadStore interface {
	// IndexPayloads adds the payload text of the project's spans to the index, in batches,
	// until the index has read every span or budget is over, and returns the coverage: the
	// part of the project's spans that the index has read, from 0 to 1. clean returns the
	// text to index, such as a redacted one, and redacted names that form: an index of the
	// other form goes first. A store that is open read-only indexes nothing.
	IndexPayloads(ctx context.Context, projectID uuid.UUID, redacted bool, clean func(string) string, budget time.Duration) (float64, error)
}

// ErrNoPayloadStore reports a search of payload text on a store that is not a PayloadStore.
var ErrNoPayloadStore = errors.New("searching payload text needs the default SQLite store")

// MaxPayloadText is the most bytes of the input, and of the output, of a span that the
// payload index reads.
const MaxPayloadText = 16 << 10

// PayloadText returns the text of a span's payloads that the payload index holds: each
// part through clean, when clean is not nil, and then cut to MaxPayloadText bytes. clean
// sees the whole part, so a cut does not split a secret before redaction.
func PayloadText(clean func(string) string, parts ...*string) string {
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == nil || *part == "" {
			continue
		}
		text := *part
		if clean != nil {
			text = clean(text)
		}
		if len(text) > MaxPayloadText {
			cut := MaxPayloadText
			for cut > 0 && !utf8.RuneStart(text[cut]) {
				cut--
			}
			text = text[:cut]
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, "\n")
}
