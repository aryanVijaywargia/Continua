package agentsetup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// member is one entry of a JSON object, with its place in the text.
type member struct {
	key                  string
	keyStart             int
	valueStart, valueEnd int
}

// skipSpace returns the first place from i on that is no white space.
func skipSpace(data []byte, i int) int {
	for i < len(data) && strings.IndexByte(" \t\r\n", data[i]) >= 0 {
		i++
	}
	return i
}

// endOf returns the end of the value that starts at i. The text has to be valid JSON.
func endOf(data []byte, i int) int {
	if data[i] == '"' {
		for i++; data[i] != '"'; i++ {
			if data[i] == '\\' {
				i++
			}
		}
		return i + 1
	}
	if data[i] != '{' && data[i] != '[' {
		for i < len(data) && strings.IndexByte(" \t\r\n,]}", data[i]) < 0 {
			i++
		}
		return i
	}
	for depth := 0; ; {
		switch data[i] {
		case '"':
			i = endOf(data, i)
			continue
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		}
		i++
		if depth == 0 {
			return i
		}
	}
}

// membersOf returns the entries of the object that starts at i.
func membersOf(data []byte, i int) (members []member) {
	for i = skipSpace(data, i+1); data[i] != '}'; {
		m := member{keyStart: i}
		end := endOf(data, i)
		_ = json.Unmarshal(data[i:end], &m.key) // It is a valid string.
		m.valueStart = skipSpace(data, skipSpace(data, end)+1)
		m.valueEnd = endOf(data, m.valueStart)
		members = append(members, m)
		if i = skipSpace(data, m.valueEnd); data[i] == ',' {
			i = skipSpace(data, i+1)
		}
	}
	return members
}

// elementsOf returns the start and the end of each element of the array that starts at i.
func elementsOf(data []byte, i int) (elements [][2]int) {
	for i = skipSpace(data, i+1); data[i] != ']'; {
		end := endOf(data, i)
		elements = append(elements, [2]int{i, end})
		if i = skipSpace(data, end); data[i] == ',' {
			i = skipSpace(data, i+1)
		}
	}
	return elements
}

// find returns the entry of a key. With the same key two times the last one counts, as for the
// programs that read the file.
func find(members []member, key string) (int, bool) {
	for i := len(members) - 1; i >= 0; i-- {
		if members[i].key == key {
			return i, true
		}
	}
	return 0, false
}

// indentAt returns the white space at the start of the line of i.
func indentAt(data []byte, i int) string {
	start := bytes.LastIndexByte(data[:i], '\n') + 1
	end := start
	for end < len(data) && (data[end] == ' ' || data[end] == '\t') {
		end++
	}
	return string(data[start:end])
}

// unitOf returns by how much the file indents.
func unitOf(data []byte) string {
	root := skipSpace(data, 0)
	if members := membersOf(data, root); len(members) > 0 {
		if indent := indentAt(data, members[0].keyStart); indent != "" && bytes.IndexByte(data[root:members[0].keyStart], '\n') >= 0 {
			return indent
		}
	}
	return "  "
}

func splice(data []byte, from, to int, text string) []byte {
	return slices.Concat(data[:from], []byte(text), data[to:])
}

// insert puts text behind the last of some entries, or into the empty object or array that starts
// at open. ends are the first place and the last end of the entries.
func insert(data []byte, open int, entries [][2]int, text func(indent string) string) []byte {
	unit := unitOf(data)
	if len(entries) == 0 {
		indent := indentAt(data, open)
		return splice(data, open+1, endOf(data, open)-1, "\n"+indent+unit+text(indent+unit)+"\n"+indent)
	}
	before := data[open+1 : entries[0][0]]
	at := entries[len(entries)-1][1]
	if bytes.IndexByte(before, '\n') < 0 {
		return splice(data, at, at, ", "+text(indentAt(data, open)))
	}
	indent := indentAt(data, entries[0][0])
	return splice(data, at, at, ",\n"+indent+text(indent))
}

// cut takes entry i away, with the comma that belongs to it.
func cut(data []byte, open int, entries [][2]int, i int) []byte {
	switch {
	case len(entries) == 1:
		return splice(data, open+1, endOf(data, open)-1, "")
	case i > 0:
		return splice(data, entries[i-1][1], entries[i][1], "")
	}
	return splice(data, entries[0][0], entries[1][0], "")
}

func spans(members []member) [][2]int {
	all := make([][2]int, len(members))
	for i, m := range members {
		all[i] = [2]int{m.keyStart, m.valueEnd}
	}
	return all
}

func written(value any, indent, unit string) string {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent(indent, unit)
	_ = encoder.Encode(value) // It is made of strings, maps and slices.
	return strings.TrimRight(out.String(), "\n")
}

// place is where a path leads: the deepest object or value that is there, and how many of the keys
// lead to it.
func place(data []byte, path []string) (at, known int) {
	at = skipSpace(data, 0)
	for known < len(path) && data[at] == '{' {
		members := membersOf(data, at)
		i, ok := find(members, path[known])
		if !ok {
			break
		}
		at, known = members[i].valueStart, known+1
	}
	return at, known
}

// setJSON gives the value at a path another one, and makes the objects on the way. It returns the
// old value, or nil, and how many of the keys were there.
func setJSON(data []byte, path []string, value any) (changed []byte, old json.RawMessage, known int, err error) {
	at, known := place(data, path)
	if known == len(path) {
		old = json.RawMessage(bytes.Clone(data[at:endOf(data, at)]))
		return splice(data, at, endOf(data, at), written(value, indentAt(data, at), unitOf(data))), old, known, nil
	}
	if data[at] != '{' {
		return nil, nil, 0, fmt.Errorf("%w: %q is no object", ErrUnknownForm, strings.Join(path[:known], "."))
	}
	for i := len(path) - 1; i > known; i-- {
		value = map[string]any{path[i]: value}
	}
	key := written(path[known], "", "")
	return insert(data, at, spans(membersOf(data, at)), func(indent string) string {
		return key + ": " + written(value, indent, unitOf(data))
	}), nil, known, nil
}

// addJSON adds a value to the array at a path.
func addJSON(data []byte, path []string, value any) (changed []byte, known int, err error) {
	at, known := place(data, path)
	if known < len(path) {
		changed, _, known, err = setJSON(data, path, []any{value})
		return changed, known, err
	}
	if data[at] != '[' {
		return nil, 0, fmt.Errorf("%w: %q is no list", ErrUnknownForm, strings.Join(path, "."))
	}
	return insert(data, at, elementsOf(data, at), func(indent string) string { return written(value, indent, unitOf(data)) }), known, nil
}

// removeJSON takes the entry at a path away, and the objects around it that are empty then, down to
// the first keep keys.
func removeJSON(data []byte, path []string, keep int) []byte {
	for n := len(path); n > 0; n-- {
		at, known := place(data, path[:n-1])
		if known < n-1 || data[at] != '{' {
			return data
		}
		members := membersOf(data, at)
		i, ok := find(members, path[n-1])
		if !ok {
			return data
		}
		if value := members[i].valueStart; n < len(path) && (n <= keep || data[skipSpace(data, value+1)] != '}') {
			return data
		}
		data = cut(data, at, spans(members), i)
	}
	return data
}

// takeJSON takes a value out of the array at a path, and the array when it is empty and none of its
// keys but the first keep ones were there before.
func takeJSON(data []byte, path []string, value any, keep int) []byte {
	at, known := place(data, path)
	if known < len(path) || data[at] != '[' {
		return data
	}
	elements := elementsOf(data, at)
	for i := len(elements) - 1; i >= 0; i-- {
		if !sameJSON(data[elements[i][0]:elements[i][1]], value) {
			continue
		}
		if len(elements) == 1 && keep < len(path) {
			return removeJSON(data, path, keep)
		}
		return cut(data, at, elements, i)
	}
	return data
}

// hasJSON is true when the place at a path has the value, or an array with it.
func hasJSON(data []byte, path []string, value any, inArray bool) bool {
	at, known := place(data, path)
	if known < len(path) {
		return false
	}
	if !inArray {
		return sameJSON(data[at:endOf(data, at)], value)
	}
	return data[at] == '[' && slices.ContainsFunc(elementsOf(data, at), func(element [2]int) bool {
		return sameJSON(data[element[0]:element[1]], value)
	})
}

// sameJSON is true when a text is a value.
func sameJSON(text []byte, value any) bool {
	var a, b any
	other, err := json.Marshal(value)
	return err == nil && json.Unmarshal(text, &a) == nil && json.Unmarshal(other, &b) == nil && reflect.DeepEqual(a, b)
}
