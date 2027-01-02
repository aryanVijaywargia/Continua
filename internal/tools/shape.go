package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/aryanvijaywargia/continua/internal/ai/redact"
	"github.com/aryanvijaywargia/continua/internal/digest"
)

const (
	// truncationRoom is the space that fit leaves free under the cap for the fields
	// that report a cut: truncated and next_offset.
	truncationRoom = 64
	// minCutString is the length that fit cuts a long string down to at most, and
	// minTinyString the one when the result does not fit with that.
	minCutString  = 256
	minTinyString = 64
	// flatSource is the source of an object that flatten made text of.
	flatSource = "result"
	// cutMark ends a string that was cut.
	cutMark = "…[cut]"
	// maxErrorChars is the length of error text in a result without payloads.
	maxErrorChars = 160
	// contentTrust is the content_trust field of every result. It covers the plain
	// fields too: the traced program also writes names, ids and tags.
	contentTrust = "untrusted_trace_data"
)

// decorate decodes a JSON object answer and marks it up for a model: each entity gets
// a url deep link into the console, and each untrusted payload goes in an envelope,
// {"untrusted": true, "source": "span.output", "text": "..."}, whose text is the
// payload's JSON (a string payload as it is). With OmitPayloads, the payloads go and
// omitted_payloads lists their sources.
func (d *Dispatcher) decorate(t *Tool, projectID uuid.UUID, body []byte) (map[string]any, error) {
	root, err := decode(body)
	if err != nil {
		return nil, err
	}
	if d.redact != nil {
		if root, err = d.redactAnswer(t, root); err != nil {
			return nil, err
		}
	}
	for _, e := range t.Entities {
		root = visit(root, e.Path, func(v any) any {
			if obj, ok := v.(map[string]any); ok {
				if ref, ok := entityRef(e.Kind, obj); ok {
					obj["url"] = d.linkBase + ref.URL(projectID)
				}
			}
			return v
		})
	}
	var omitted []string
	for _, u := range t.Untrusted {
		root = visit(root, u.Path, func(v any) any {
			if v == nil {
				return nil
			}
			if d.omitPayloads && !u.isError() {
				omitted = append(omitted, u.Source)
				return removed{}
			}
			text, ok := v.(string)
			if !ok {
				var encoded []byte
				encoded, err = encode(v)
				text = string(encoded)
			}
			if d.omitPayloads {
				text = cutError(text)
			}
			return envelope(u.Source, text)
		})
		if err != nil {
			return nil, err
		}
	}
	obj, ok := root.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("the answer is a JSON %T, not an object", root)
	}
	obj["content_trust"] = contentTrust
	if len(omitted) > 0 {
		slices.Sort(omitted)
		obj["omitted_payloads"] = slices.Compact(omitted)
	}
	return obj, nil
}

func decode(body []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("decode the answer: %w", err)
	}
	return root, nil
}

// redactAnswer redacts an answer, except for the text that the API handler cut from
// redacted text (handlerRedacts). A cut can make that text look like another value, such
// as a part of a long number like a phone number, and a window must not lose it.
func (d *Dispatcher) redactAnswer(t *Tool, root any) (any, error) {
	var kept []any
	for _, u := range t.Untrusted {
		if handlerRedacts(u.Source) {
			root = visit(root, u.Path, func(v any) any {
				kept = append(kept, v)
				return nil
			})
		}
	}
	body, err := encode(root)
	if err != nil {
		return nil, err
	}
	if root, err = decode([]byte(d.redact(string(body)))); err != nil {
		return nil, err
	}
	for _, u := range t.Untrusted {
		if handlerRedacts(u.Source) {
			root = visit(root, u.Path, func(any) any {
				v := kept[0]
				kept = kept[1:]
				return v
			})
		}
	}
	return root, nil
}

// handlerRedacts reports a field that its API handler makes from redacted text: a window
// of a payload, and a snippet around a match.
func handlerRedacts(source string) bool {
	return source == "span.payload" || source == "span.snippet"
}

// cutError cuts error text to maxErrorChars characters.
func cutError(text string) string {
	runes := []rune(text)
	if len(runes) <= maxErrorChars {
		return text
	}
	return string(runes[:maxErrorChars-utf8.RuneCountInString(cutMark)]) + cutMark
}

// removed is the value that takes the old one out of its object or array in visit.
type removed struct{}

// visit replaces each value at path in v with fn of it, and returns v. "*" in path
// stands for each item of an array. A path that v lacks changes nothing.
func visit(v any, path []string, fn func(any) any) any {
	if len(path) == 0 {
		return fn(v)
	}
	switch x := v.(type) {
	case map[string]any:
		if child, ok := x[path[0]]; ok {
			x[path[0]] = visit(child, path[1:], fn)
			if x[path[0]] == (removed{}) {
				delete(x, path[0])
			}
		}
	case []any:
		if path[0] == "*" {
			for i := range x {
				x[i] = visit(x[i], path[1:], fn)
			}
			return slices.DeleteFunc(x, func(item any) bool { return item == removed{} })
		}
	}
	return v
}

// fit cuts root until its encoding is at most limit bytes, with truncationRoom to
// spare once it cuts anything. Each round cuts the largest part: an array loses items
// from its end (it keeps one), a string loses its tail (it keeps minCutString bytes, or
// minTinyString when nothing else is left to cut).
// Strings share a cut: the longest ones end at about one length, so of a large input
// and a large output the model reads a part of each.
// When no part is left, flatten turns an object into text that the next round cuts.
// A cut top-level array k makes the root field k_truncated true where the answer has one.
// page is the number of items that a cut top-level array kept, the page of a paged
// tool, or -1 when no top-level array was cut. fit fails when root still does not fit.
func fit(root map[string]any, limit int) (page int, cut bool, err error) {
	page = -1
	minString := minCutString
	for {
		size, err := encodedLen(root)
		if err != nil {
			return -1, false, err
		}
		target := limit
		if cut || size > limit {
			target = limit - truncationRoom
		}
		if size <= target {
			return page, cut, nil
		}
		var parts []part
		for _, k := range slices.Sorted(maps.Keys(root)) {
			set := func(n any) {
				root[k] = n
				if _, ok := root[k+"_truncated"].(bool); ok {
					root[k+"_truncated"] = true
				}
			}
			if err := collect(root[k], set, true, minString, &parts); err != nil {
				return -1, false, err
			}
		}
		if len(parts) == 0 {
			flattened, err := flatten(root, size-target, minString)
			switch {
			case err != nil:
				return -1, false, err
			case flattened:
				cut = true
			case minString > minTinyString:
				minString = minTinyString
			default:
				return -1, false, fmt.Errorf("the result of %d bytes does not fit in %d", size, limit)
			}
			continue
		}
		largest := parts[0]
		for _, p := range parts[1:] {
			if p.size > largest.size {
				largest = p
			}
		}
		excess := size - target
		if _, ok := largest.value.(string); ok {
			excess = min(excess, largest.size-fairSize(parts, excess))
		}
		kept, err := largest.cut(excess)
		if err != nil {
			return -1, false, err
		}
		if largest.page {
			page = kept
		}
		cut = true
	}
}

// windowText returns the text of an answer that is a window of a longer text.
func windowText(root map[string]any) (string, bool) {
	text, ok := root["text"].(map[string]any)
	if _, hasOffset := root["offset"]; !ok || !hasOffset {
		return "", false
	}
	return text["text"].(string), true
}

// resumeWindow sets next_offset of a window that fit may have cut from window to the first
// character that it lacks. The cut leaves no part of a placeholder.
func (d *Dispatcher) resumeWindow(root map[string]any, window string) error {
	text := root["text"].(map[string]any)
	if text["text"] == window {
		return nil
	}
	offset, err := root["offset"].(json.Number).Int64()
	if err != nil {
		return fmt.Errorf("read the offset: %w", err)
	}
	kept := strings.TrimSuffix(text["text"].(string), cutMark)
	var placeholders [][]int
	if d.redact != nil {
		placeholders = redact.FindPlaceholders(window)
	}
	for _, at := range placeholders {
		if at[0] < len(kept) && len(kept) < at[1] {
			kept = window[:at[0]]
		}
	}
	text["text"] = kept + cutMark
	root["next_offset"] = int(offset) + digest.CharOffset(window, placeholders, len(kept))
	return nil
}

// fairSize returns the size that the largest strings of parts must shrink to so that all
// strings together lose excess bytes, or 0 when they are smaller than excess.
func fairSize(parts []part, excess int) int {
	var sizes []int
	for _, p := range parts {
		if _, ok := p.value.(string); ok {
			sizes = append(sizes, p.size)
		}
	}
	slices.Sort(sizes)
	slices.Reverse(sizes)
	// The n largest strings shrink to one size, which must not be under the next one.
	total := 0
	for i, size := range sizes {
		total += size
		fair := (total - excess) / (i + 1)
		if i+1 == len(sizes) || fair >= sizes[i+1] {
			return max(fair, 0)
		}
	}
	return 0
}

// flatten replaces one object below root with its JSON text in an untrusted envelope,
// whose text fit can cut. It goes down through the largest containers, and stops at the
// object where no container alone is over excess. The ids of the object stay beside the
// text, so that Refs still finds the entity. It reports false when it finds none.
func flatten(root map[string]any, excess, minString int) (bool, error) {
	var current any = root
	set := func(any) {}
	for depth := 0; ; depth++ {
		child, size, setChild, err := largestContainer(current, minString)
		if err != nil {
			return false, err
		}
		object, isObject := current.(map[string]any)
		if child != nil && (depth == 0 || !isObject || size > excess) {
			current, set = child, setChild
			continue
		}
		if depth == 0 || !isObject {
			return false, nil
		}
		flat := map[string]any{}
		for _, name := range []string{"id", "trace_id", "span_id", "run_id"} {
			if id, ok := object[name].(string); ok {
				flat[name] = id
				delete(object, name)
			}
		}
		text, err := encode(object)
		if err != nil {
			return false, err
		}
		maps.Copy(flat, envelope(flatSource, string(text)))
		set(flat)
		return true, nil
	}
}

// largestContainer returns the largest object or array directly in v, with its size and
// a function that replaces it, or nil. It skips an envelope, which must stay whole, and
// a container so small that its envelope would save nothing.
func largestContainer(v any, minString int) (child any, size int, set func(any), err error) {
	size = 2 * minString
	consider := func(c any, setC func(any)) error {
		switch x := c.(type) {
		case map[string]any:
			if x["untrusted"] == true {
				return nil
			}
		case []any:
		default:
			return nil
		}
		n, err := encodedLen(c)
		if n > size {
			child, size, set = c, n, setC
		}
		return err
	}
	switch x := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			if err := consider(x[k], func(n any) { x[k] = n }); err != nil {
				return nil, 0, nil, err
			}
		}
	case []any:
		for i := range x {
			if err := consider(x[i], func(n any) { x[i] = n }); err != nil {
				return nil, 0, nil, err
			}
		}
	}
	return child, size, set, nil
}

// envelope marks text from source as data that a model must not take for instructions.
func envelope(source, text string) map[string]any {
	return map[string]any{"untrusted": true, "source": source, "text": text}
}

// part is an array or a string that fit may cut.
type part struct {
	value any
	size  int
	set   func(any)
	// page reports a top-level array.
	page bool
	// minString is the length that a string keeps at least.
	minString int
}

// collect appends the parts of v that fit may cut, in a fixed order: arrays with more
// than one item and strings longer than minString with its mark. top reports that v
// is a property of the answer's root.
func collect(v any, set func(any), top bool, minString int, parts *[]part) error {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			if err := collect(x[k], func(n any) { x[k] = n }, false, minString, parts); err != nil {
				return err
			}
		}
	case []any:
		if len(x) > 1 {
			size, err := encodedLen(x)
			if err != nil {
				return err
			}
			*parts = append(*parts, part{value: x, size: size, set: set, page: top})
		}
		for i := range x {
			if err := collect(x[i], func(n any) { x[i] = n }, false, minString, parts); err != nil {
				return err
			}
		}
	case string:
		if len(x) > minString+len(cutMark) {
			size, err := encodedLen(x)
			if err != nil {
				return err
			}
			*parts = append(*parts, part{value: x, size: size, set: set, minString: minString})
		}
	}
	return nil
}

// cut shortens the part by at least excess encoded bytes where it can, and by no more
// than it must. It returns the items an array kept.
func (p part) cut(excess int) (int, error) {
	if s, ok := p.value.(string); ok {
		prefix := func(n int) string {
			for n > 0 && !utf8.RuneStart(s[n]) {
				n--
			}
			return s[:n] + cutMark
		}
		// Escapes make the encoded text longer than s, so the search measures it.
		var err error
		tooLong := sort.Search(len(s)-p.minString, func(i int) bool {
			size, encodeErr := encodedLen(prefix(p.minString + i))
			err = errors.Join(err, encodeErr)
			return size > p.size-excess
		})
		p.set(prefix(p.minString + max(tooLong-1, 0)))
		return 0, err
	}
	items := p.value.([]any)
	n := len(items)
	for n > 1 && excess > 0 {
		n--
		size, err := encodedLen(items[n])
		if err != nil {
			return 0, err
		}
		excess -= size + len(",")
	}
	p.set(items[:n])
	return n, nil
}

// encode returns the compact JSON of v without HTML escaping, as a model reads it.
func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func encodedLen(v any) (int, error) {
	encoded, err := encode(v)
	return len(encoded), err
}
