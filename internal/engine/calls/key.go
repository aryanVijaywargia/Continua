package calls

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/aryanvijaywargia/continua/internal/engine/policy"
)

// Key returns the call key of c without the paths of c.IgnoreArgs. A caller counts the occurrences of
// its calls by it, with the paths that the run leaves out (ignoredArgs).
func (c *Call) Key() (string, error) {
	ignored := make([]policy.Path, len(c.IgnoreArgs))
	for i, text := range c.IgnoreArgs {
		var err error
		if ignored[i], err = policy.ParsePath(text); err != nil {
			return "", err
		}
	}
	argsHash, err := hashArgs(c.Args, ignored)
	if err != nil {
		return "", err
	}
	return c.callKey(argsHash), nil
}

// callKey names what c calls: "{server}/{tool}:{args_hash[0:16]}", or the name of an SDK
// step. Calls of a run with the same call key are the same call, made again.
func (c *Call) callKey(argsHash string) string {
	if c.StepName != nil {
		return *c.StepName
	}
	return c.keyPrefix() + argsHash[:16]
}

// keyPrefix is the start of the step keys of all calls of the same tool or step name: up to the ":"
// before the hash, or the "#" before the number.
func (c *Call) keyPrefix() string {
	if c.StepName != nil {
		return *c.StepName + "#"
	}
	called := string(c.Kind)
	if c.Tool != nil {
		called = *c.Tool
	}
	if c.Server != nil {
		called = *c.Server + "/" + called
	}
	return called + ":"
}

// hashArgs returns the SHA-256, in lowercase hex, of the canonical JSON of args without the
// ignored paths (ignoredArgs). A call with the arguments null hashes as one with none, {}.
//
// Arguments with a key twice in one object hash as their text: programs do not agree on which value
// counts, so an approval of {"a": 2} is not one of {"a": 1, "a": 2}.
func hashArgs(args json.RawMessage, ignored []policy.Path) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(args))
	decoder.UseNumber()
	var v any
	if err := decoder.Decode(&v); err != nil {
		return "", fmt.Errorf("decode the arguments: %w", err)
	}
	if policy.RepeatsKey(args, v) {
		var text bytes.Buffer
		if err := json.Compact(&text, args); err != nil {
			return "", fmt.Errorf("compact the arguments: %w", err)
		}
		sum := sha256.Sum256(text.Bytes())
		return hex.EncodeToString(sum[:]), nil
	}
	if v == nil {
		v = map[string]any{}
	}
	for _, path := range ignored {
		v = path.Remove(v)
	}
	var canonical bytes.Buffer
	writeCanonical(&canonical, v)
	sum := sha256.Sum256(canonical.Bytes())
	return hex.EncodeToString(sum[:]), nil
}

// writeCanonical writes v, which a json.Decoder with UseNumber decoded, in the JSON
// Canonicalization Scheme (RFC 8785).
func writeCanonical(b *bytes.Buffer, v any) {
	switch v := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(v))
	case json.Number:
		b.WriteString(CanonicalNumber(v.String()))
	case string:
		writeCanonicalString(b, v)
	case []any:
		b.WriteByte('[')
		for i, element := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			writeCanonical(b, element)
		}
		b.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(v))
		for key := range v {
			keys = append(keys, key)
		}
		// The scheme sorts keys by their UTF-16 code units.
		slices.SortFunc(keys, func(a, b string) int {
			return slices.Compare(utf16.Encode([]rune(a)), utf16.Encode([]rune(b)))
		})
		b.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			writeCanonicalString(b, key)
			b.WriteByte(':')
			writeCanonical(b, v[key])
		}
		b.WriteByte('}')
	}
}

// CanonicalNumber formats a JSON number as ECMAScript does. RFC 8785 rounds each number
// to a double, and the calls for two large ids could then have one key: an integer that a
// double cannot hold, and a number outside its range, keep their text.
func CanonicalNumber(text string) string {
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return text
	}
	if f == 0 {
		return "0" // also for -0
	}
	digits := strconv.FormatFloat(f, 'f', -1, 64)
	if isInteger := !strings.ContainsAny(text, ".eE"); isInteger && digits != text {
		return text
	}
	if abs := math.Abs(f); abs < 1e-6 || abs >= 1e21 {
		mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
		return mantissa + "e" + exponent[:1] + strings.TrimLeft(exponent[1:], "0")
	}
	return digits
}

func writeCanonicalString(b *bytes.Buffer, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}
