package policy

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
)

// Path is a path in the arguments or the result of a call: object keys (string) and array indexes (int).
type Path []any

// A key without quotes has ASCII letters, digits, _ and -. With another character, a path would
// look as if it worked, and name a key that no call has.
var (
	pathKey   = regexp.MustCompile(`^\.([A-Za-z0-9_-]+)`)
	pathIndex = regexp.MustCompile(`^\[(0|[1-9]\d*)\]`)
)

// ParsePath parses the small JSONPath subset of the policy: "$" and then ".key", "[n]" or
// ["key"], at least once, such as "$.meta.request_id" or "$.items[0].nonce". The key in quotes
// is a JSON string, for a key with a dot, a space or another character. A character that nobody
// can see is refused there too: it needs its JSON escape.
func ParsePath(text string) (Path, error) {
	steps, ok := strings.CutPrefix(text, "$")
	p, rest := cutPath(steps)
	if !ok || len(p) == 0 || rest != "" || strings.ContainsFunc(text, invisible) {
		return nil, fmt.Errorf(`%q is not an argument path such as $.key, $.list[0] or $["a key"]. `+
			"A key with a character that is not a-z, A-Z, 0-9, _ or - needs the last form, and an invisible character its escape there", text)
	}
	return p, nil
}

// String returns the path as ParsePath reads it.
func (p Path) String() string {
	var b strings.Builder
	b.WriteByte('$')
	for _, step := range p {
		switch step := step.(type) {
		case int:
			fmt.Fprintf(&b, "[%d]", step)
		case string:
			if key := pathKey.FindString("." + step); len(key) == len(step)+1 {
				b.WriteString(key)
				continue
			}
			b.WriteString(`["`)
			for _, unit := range utf16.Encode([]rune(step)) {
				fmt.Fprintf(&b, `\u%04x`, unit) // so also an invisible character can be read again
			}
			b.WriteString(`"]`)
		}
	}
	return b.String()
}

// cutPath cuts the steps of a path, .key, [n] or ["key"], from the start of text, until
// something else follows.
func cutPath(text string) (p Path, rest string) {
	for {
		if key := pathKey.FindStringSubmatch(text); key != nil {
			p, text = append(p, key[1]), text[len(key[0]):]
			continue
		}
		if index := pathIndex.FindStringSubmatch(text); index != nil {
			n, err := strconv.Atoi(index[1])
			if err != nil {
				return p, text
			}
			p, text = append(p, n), text[len(index[0]):]
			continue
		}
		key, after, ok := cutQuotedKey(text)
		if !ok {
			return p, text
		}
		p, text = append(p, key), after
	}
}

// invisible reports whether a reader of the document cannot see the character, or can take it
// for a space.
func invisible(r rune) bool {
	return !unicode.IsPrint(r) || unicode.In(r, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point)
}

// cutQuotedKey cuts ["key"] from the start of text.
func cutQuotedKey(text string) (key, rest string, ok bool) {
	quoted, ok := strings.CutPrefix(text, "[")
	if !ok || !strings.HasPrefix(quoted, `"`) {
		return "", "", false
	}
	decoder := json.NewDecoder(strings.NewReader(quoted))
	if decoder.Decode(&key) != nil {
		return "", "", false
	}
	rest, ok = strings.CutPrefix(quoted[decoder.InputOffset():], "]")
	return key, rest, ok
}

// hasReplacement reports whether a key of the path has U+FFFD (notUnicode).
func (p Path) hasReplacement() bool { return hasReplacement([]any(p)) }

// lookup returns the value at the path in v, a value that a json.Decoder decoded.
func (p Path) lookup(v any) (value any, found bool) {
	for _, step := range p {
		switch step := step.(type) {
		case string:
			object, _ := v.(map[string]any)
			if v, found = object[step]; !found {
				return nil, false
			}
		case int:
			array, _ := v.([]any)
			if step >= len(array) {
				return nil, false
			}
			v = array[step]
		}
	}
	return v, true
}

// Remove removes the path from v, a value that a json.Decoder decoded, and returns v. A key
// goes from its object. An array element becomes null, so the other elements keep their
// indexes. A path that v does not have changes nothing.
func (p Path) Remove(v any) any {
	switch step := p[0].(type) {
	case string:
		object, ok := v.(map[string]any)
		switch {
		case !ok:
		case len(p) == 1:
			delete(object, step)
		default:
			if child, ok := object[step]; ok {
				object[step] = p[1:].Remove(child)
			}
		}
	case int:
		array, ok := v.([]any)
		switch {
		case !ok || step >= len(array):
		case len(p) == 1:
			array[step] = nil
		default:
			array[step] = p[1:].Remove(array[step])
		}
	}
	return v
}
