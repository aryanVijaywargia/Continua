package policy

import (
	"fmt"
	"strconv"
	"strings"
)

// Path is a path in the arguments of a call: object keys (string) and array indexes (int).
type Path []any

// ParsePath parses the small JSONPath subset of the policy: "$" and then ".key" or "[n]", at
// least once, such as "$.meta.request_id" or "$.items[0].nonce".
func ParsePath(text string) (Path, error) {
	rest, ok := strings.CutPrefix(text, "$")
	var p Path
	for ok && rest != "" {
		switch rest[0] {
		case '.':
			end := strings.IndexAny(rest[1:], ".[") + 1
			if end == 0 {
				end = len(rest)
			}
			key := rest[1:end]
			// A * is no key here: JSONPath has it for each key.
			p, ok = append(p, key), key != "" && key != "*"
			rest = rest[end:]
		case '[':
			end := strings.IndexByte(rest, ']')
			index, err := strconv.Atoi(rest[1:max(end, 1)])
			p, ok = append(p, index), end > 1 && err == nil && index >= 0
			rest = rest[end+1:]
		default:
			ok = false
		}
	}
	if !ok || len(p) == 0 {
		return nil, fmt.Errorf("%q is not an argument path such as $.key or $.list[0]", text)
	}
	return p, nil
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
