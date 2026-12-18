package store

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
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
// part through clean, when clean is not nil, then as plain text (plainPayload), and then
// cut to MaxPayloadText bytes. clean sees the whole stored part, so a cut does not split a
// secret before redaction, and a redactor that reads JSON keys still sees them.
func PayloadText(clean func(string) string, parts ...*string) string {
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == nil {
			continue
		}
		text := *part
		if clean != nil {
			text = clean(text)
		}
		text = plainPayload(text)
		if text == "" {
			continue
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

// plainPayload returns the words of a stored payload as plain text. Of a JSON document,
// that is its keys, strings and numbers, in order, one a line. Of other text, such as a
// cut document, that is the text with each JSON escape decoded: an escaped character
// would otherwise join the word after it, as "n" does in "line\nSecond".
func plainPayload(text string) string {
	if !json.Valid([]byte(text)) {
		return unescapeJSON(text)
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var b strings.Builder
	for {
		token, err := decoder.Token()
		if err != nil {
			// The end of the document, which json.Valid checked.
			return b.String()
		}
		var word string
		switch v := token.(type) {
		case string:
			word = v
		case json.Number:
			word = v.String()
		default:
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(word)
	}
}

// unescapeJSON decodes each \uXXXX escape of text and puts a space in place of each other
// escape. A \uXXXX that is not a whole character, such as half of a surrogate pair, is a
// space too.
func unescapeJSON(text string) string {
	if !strings.Contains(text, `\`) {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); i++ {
		if text[i] != '\\' || i+1 == len(text) {
			b.WriteByte(text[i])
			continue
		}
		i++
		if text[i] != 'u' {
			b.WriteByte(' ')
			continue
		}
		r, size := unicodeEscape(text[i-1:])
		b.WriteRune(r)
		i += size - 2
	}
	return b.String()
}

// unicodeEscape decodes the \uXXXX escape, or the surrogate pair of two, at the start of
// text. It returns the character, or a space when there is none, and the bytes it read.
func unicodeEscape(text string) (r rune, size int) {
	r, ok := hex4(text)
	if !ok {
		return ' ', 2
	}
	if utf16.IsSurrogate(r) {
		if low, ok := hex4(text[min(6, len(text)):]); ok {
			if pair := utf16.DecodeRune(r, low); pair != utf8.RuneError {
				return pair, 12
			}
		}
		return ' ', 6
	}
	return r, 6
}

// hex4 decodes the \uXXXX escape at the start of text.
func hex4(text string) (rune, bool) {
	if len(text) < 6 || text[0] != '\\' || text[1] != 'u' {
		return 0, false
	}
	n, err := strconv.ParseUint(text[2:6], 16, 32)
	return rune(n), err == nil
}
