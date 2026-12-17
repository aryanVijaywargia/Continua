package digest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"regexp/syntax"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Byte counts of text around a match: for a find snippet, and for a grep segment
// of a long line.
const (
	snippetContext = 80
	grepContext    = 200
	maxMatchBytes  = 200
)

// maxIndentDepth is the nesting up to which PayloadText indents a value. Indentation
// grows with the square of the depth: 18 KB nested 9,000 deep becomes 162 MB.
const maxIndentDepth = 50

// maxSearchBytes is the length of text that Grep and FindMatches search.
const maxSearchBytes = 256 << 10

// Limits of a pattern. The instruction count bounds the time to find one match, which
// nothing can interrupt: .{0,1000} twenty times is 180 characters, and reads 64 KB in
// 11 s.
const (
	maxPatternChars        = 500
	maxPatternInstructions = 2500
)

// CompilePattern compiles an RE2 pattern, in which ^ and $ match at line starts and
// ends. It fails for a pattern that is too long or too slow to search with.
func CompilePattern(pattern string) (*regexp.Regexp, error) {
	if utf8.RuneCountInString(pattern) > maxPatternChars {
		return nil, fmt.Errorf("the pattern is longer than %d characters", maxPatternChars)
	}
	parsed, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return nil, err
	}
	prog, err := syntax.Compile(parsed.Simplify())
	if err != nil {
		return nil, err
	}
	if len(prog.Inst) > maxPatternInstructions {
		return nil, errors.New("the pattern is too complex: use smaller repeat counts")
	}
	return regexp.Compile("(?m)" + pattern)
}

// marshalEscapes decodes the escapes that json.Marshal writes for characters that JSON
// does not need escaped. The first pair keeps an escaped backslash whole.
var marshalEscapes = strings.NewReplacer(
	`\\`, `\\`, `\u003c`, "<", `\u003e`, ">", `\u0026`, "&", `\u2028`, "\u2028", `\u2029`, "\u2029",
)

// PayloadText renders a JSON value as text: a string as its contents, anything else
// as indented JSON, or as compact JSON when it is deeply nested. SQLite stores the
// output of json.Marshal and Postgres normalizes it, so PayloadText decodes the
// escapes that only the first has.
func PayloadText(raw json.RawMessage) (string, error) {
	var text string
	if len(raw) > 0 && raw[0] == '"' {
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", fmt.Errorf("decode JSON string: %w", err)
		}
		return text, nil
	}
	var out bytes.Buffer
	if nestingDepth(raw) > maxIndentDepth {
		if err := json.Compact(&out, raw); err != nil {
			return "", fmt.Errorf("compact JSON: %w", err)
		}
	} else if err := json.Indent(&out, raw, "", "  "); err != nil {
		return "", fmt.Errorf("indent JSON: %w", err)
	}
	return marshalEscapes.Replace(out.String()), nil
}

// nestingDepth returns how deep the objects and arrays of a JSON value nest.
func nestingDepth(raw json.RawMessage) int {
	depth, deepest := 0, 0
	inString := false
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case inString && c == '\\':
			i++
		case c == '"':
			inString = !inString
		case inString:
		case c == '{' || c == '[':
			depth++
			deepest = max(deepest, depth)
		case c == '}' || c == ']':
			depth--
		}
	}
	return deepest
}

// ResolvePath returns the value that a dotted path such as output.choices.0.text
// names in doc. A part of the path is an array index or an object key. A key can hold
// dots, as gen_ai.request.model does: the longest key that leads to a value wins.
// ResolvePath fails when the path names no value.
func ResolvePath(doc json.RawMessage, path string) (json.RawMessage, error) {
	var array []json.RawMessage
	if json.Unmarshal(doc, &array) == nil && array != nil {
		segment, rest, nested := strings.Cut(path, ".")
		index, err := strconv.Atoi(segment)
		if err != nil || index < 0 || index >= len(array) {
			return nil, fmt.Errorf("no array index %q", segment)
		}
		if !nested {
			return array[index], nil
		}
		return ResolvePath(array[index], rest)
	}

	var object map[string]json.RawMessage
	if json.Unmarshal(doc, &object) != nil {
		return nil, fmt.Errorf("%q is not in an object or array", path)
	}
	for end := len(path); end >= 0; end = strings.LastIndexByte(path[:end], '.') {
		value, ok := object[path[:end]]
		if !ok {
			continue
		}
		if end == len(path) {
			return value, nil
		}
		if found, err := ResolvePath(value, path[end+1:]); err == nil {
			return found, nil
		}
	}
	return nil, fmt.Errorf("no value at %q", path)
}

// findAll returns the positions of the first limit matches of re in text, or of all
// matches when limit is negative. It reports that the search is not complete when ctx
// ends first or the text is longer than maxSearchBytes.
//
// A pattern such as a.*b|a can read the rest of the text at every match, so findAll
// asks for 1, 2, 4 and more matches and looks at ctx in between.
func findAll(ctx context.Context, re *regexp.Regexp, text string, limit int) (found [][]int, complete bool) {
	searched := text[:runeStart(text, maxSearchBytes)]
	for n := 1; ctx.Err() == nil; n *= 2 {
		if limit >= 0 {
			n = min(n, limit)
		}
		found = re.FindAllStringIndex(searched, n)
		if len(found) < n || n == limit {
			return found, len(searched) == len(text)
		}
	}
	return found, false
}

// Grep returns the parts of text that match re, one per line: each matching line,
// or the text around each match when the line is long. It reports that the search is
// not complete as findAll does.
func Grep(ctx context.Context, re *regexp.Regexp, text string) (lines string, complete bool) {
	type segment struct{ from, to int }
	var segments []segment
	found, complete := findAll(ctx, re, text, -1)
	for _, match := range found {
		from := runeStart(text, match[0]-grepContext)
		from += strings.LastIndexByte(text[from:match[0]], '\n') + 1
		to := max(match[1], runeStart(text, match[1]+grepContext))
		if next := strings.IndexByte(text[match[1]:to], '\n'); next >= 0 {
			to = match[1] + next
		}
		if n := len(segments); n > 0 && from <= segments[n-1].to {
			segments[n-1].to = max(segments[n-1].to, to)
			continue
		}
		segments = append(segments, segment{from: from, to: to})
	}

	parts := make([]string, len(segments))
	for i, s := range segments {
		parts[i] = clip(text, s.from, s.to)
	}
	return strings.Join(parts, "\n"), complete
}

// Window is a run of characters of a text.
type Window struct {
	Text       string
	Offset     int
	TotalChars int
	// NextOffset is the offset after the window, or nil when the window reaches the
	// end of the text.
	NextOffset *int
}

// WindowOf returns the characters of text from offset, at most maxChars of them and at
// most maxBytes of JSON. Each of atoms, positions in text in order, counts as one
// character. In redacted text they are the placeholders: their numbers, and so their
// lengths, can differ from one request to the next, and the offsets must not.
func WindowOf(text string, atoms [][]int, offset, maxChars, maxBytes int) Window {
	// starts holds the position of each character, and the end of text.
	starts := make([]int, 0, len(text)+1)
	for i := range text {
		for len(atoms) > 0 && i >= atoms[0][1] {
			atoms = atoms[1:]
		}
		if len(atoms) == 0 || i <= atoms[0][0] {
			starts = append(starts, i)
		}
	}
	total := len(starts)
	starts = append(starts, len(text))

	start := min(offset, total)
	end := start
	for size := 0; end < total && end-start < maxChars; end++ {
		for _, r := range text[starts[end]:starts[end+1]] {
			size += jsonLen(r)
		}
		if size > maxBytes {
			break
		}
	}
	window := Window{Text: text[starts[start]:starts[end]], Offset: offset, TotalChars: total}
	if end < total {
		window.NextOffset = &end
	}
	return window
}

// CharOffset returns the offset, in the characters of WindowOf, of position at in text.
// The atoms are ASCII.
func CharOffset(text string, atoms [][]int, at int) int {
	offset := utf8.RuneCountInString(text[:at])
	for _, atom := range atoms {
		if atom[0] >= at {
			break
		}
		offset -= min(at, atom[1]-1) - atom[0]
	}
	return offset
}

// jsonLen is the most bytes that r takes in a JSON string that encoding/json writes
// without HTML escapes.
func jsonLen(r rune) int {
	switch {
	case r == '"', r == '\\', r == '\n', r == '\r', r == '\t':
		return 2
	case r < ' ', r == '\u2028', r == '\u2029':
		return 6
	}
	return utf8.RuneLen(r)
}

// Match is one match of a pattern in a text.
type Match struct {
	// Offset is the character offset of the match in the text, as WindowOf counts.
	Offset int
	// Snippet is the match with the text around it, whitespace collapsed.
	Snippet string
}

// FindMatches returns the first limit matches of re in text, whose atoms are those of
// WindowOf. It reports that the search is not complete as findAll does.
func FindMatches(ctx context.Context, re *regexp.Regexp, text string, atoms [][]int, limit int) (matches []Match, complete bool) {
	found, complete := findAll(ctx, re, text, limit)
	matches = make([]Match, len(found))
	for i, match := range found {
		end := min(match[1], match[0]+maxMatchBytes)
		from := runeStart(text, match[0]-snippetContext)
		to := runeStart(text, end+snippetContext)
		matches[i] = Match{
			Offset:  CharOffset(text, atoms, match[0]),
			Snippet: strings.Join(strings.Fields(clip(text, from, to)), " "),
		}
	}
	return matches, complete
}

// clip returns text[from:to], with "…" at an end that cuts a line of text.
func clip(text string, from, to int) string {
	clipped := text[from:to]
	if from > 0 && text[from-1] != '\n' {
		clipped = "…" + clipped
	}
	if to < len(text) && text[to] != '\n' {
		clipped += "…"
	}
	return clipped
}

// runeStart returns the start of the character at byte i of text, with i kept
// inside text.
func runeStart(text string, i int) int {
	i = max(0, min(i, len(text)))
	for i > 0 && i < len(text) && !utf8.RuneStart(text[i]) {
		i--
	}
	return i
}
