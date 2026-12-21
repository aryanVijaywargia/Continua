package policy

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// Path is a path in the arguments of a call: object keys (string) and array indexes (int).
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
	rest, ok := strings.CutPrefix(text, "$")
	ok = ok && !strings.ContainsFunc(text, invisible)
	var p Path
	for ok && rest != "" {
		if key := pathKey.FindStringSubmatch(rest); key != nil {
			p, rest = append(p, key[1]), rest[len(key[0]):]
		} else if index := pathIndex.FindStringSubmatch(rest); index != nil {
			n, err := strconv.Atoi(index[1])
			p, rest, ok = append(p, n), rest[len(index[0]):], err == nil
		} else {
			var key string
			key, rest, ok = cutQuotedKey(rest)
			p = append(p, key)
		}
	}
	if !ok || len(p) == 0 {
		return nil, fmt.Errorf(`%q is not an argument path such as $.key, $.list[0] or $["a key"]. `+
			"A key with a character that is not a-z, A-Z, 0-9, _ or - needs the last form, and an invisible character its escape there", text)
	}
	return p, nil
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
