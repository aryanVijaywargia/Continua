package digest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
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

// PayloadText renders a JSON value as text: a string as its contents, anything else
// as indented JSON.
func PayloadText(raw json.RawMessage) (string, error) {
	var text string
	if len(raw) > 0 && raw[0] == '"' {
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", fmt.Errorf("decode JSON string: %w", err)
		}
		return text, nil
	}
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return "", fmt.Errorf("indent JSON: %w", err)
	}
	return out.String(), nil
}

// ResolvePath returns the value that a dotted path such as output.choices.0.text
// names in doc. A segment is an object key or an array index. It fails when the
// path names no value.
func ResolvePath(doc json.RawMessage, path string) (json.RawMessage, error) {
	current := doc
	for segment := range strings.SplitSeq(path, ".") {
		var object map[string]json.RawMessage
		var array []json.RawMessage
		if json.Unmarshal(current, &object) == nil {
			value, ok := object[segment]
			if !ok {
				return nil, fmt.Errorf("no key %q", segment)
			}
			current = value
			continue
		}
		if json.Unmarshal(current, &array) != nil {
			return nil, fmt.Errorf("%q is not in an object or array", segment)
		}
		index, err := strconv.Atoi(segment)
		if err != nil || index < 0 || index >= len(array) {
			return nil, fmt.Errorf("no array index %q", segment)
		}
		current = array[index]
	}
	return current, nil
}

// Grep returns the parts of text that match re, one per line: each matching line,
// or the text around each match when the line is long.
func Grep(text string, re *regexp.Regexp) string {
	type segment struct{ from, to int }
	var segments []segment
	for _, match := range re.FindAllStringIndex(text, -1) {
		lineStart := strings.LastIndexByte(text[:match[0]], '\n') + 1
		lineEnd := len(text)
		if next := strings.IndexByte(text[match[1]:], '\n'); next >= 0 {
			lineEnd = match[1] + next
		}
		from := max(lineStart, runeStart(text, match[0]-grepContext))
		to := min(lineEnd, runeStart(text, match[1]+grepContext))
		if n := len(segments); n > 0 && from <= segments[n-1].to {
			segments[n-1].to = max(segments[n-1].to, to)
			continue
		}
		segments = append(segments, segment{from: from, to: to})
	}

	lines := make([]string, len(segments))
	for i, s := range segments {
		lines[i] = clip(text, s.from, s.to)
	}
	return strings.Join(lines, "\n")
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

// WindowOf returns at most maxChars characters of text from offset.
func WindowOf(text string, offset, maxChars int) Window {
	runes := []rune(text)
	start := min(offset, len(runes))
	end := min(start+maxChars, len(runes))
	window := Window{Text: string(runes[start:end]), Offset: offset, TotalChars: len(runes)}
	if end < len(runes) {
		window.NextOffset = &end
	}
	return window
}

// Match is one match of a pattern in a text.
type Match struct {
	// Offset is the character offset of the match in the text.
	Offset int
	// Snippet is the match with the text around it, whitespace collapsed.
	Snippet string
}

// FindMatches returns the first limit matches of re in text.
func FindMatches(re *regexp.Regexp, text string, limit int) []Match {
	found := re.FindAllStringIndex(text, limit)
	matches := make([]Match, len(found))
	for i, match := range found {
		end := min(match[1], match[0]+maxMatchBytes)
		from := runeStart(text, match[0]-snippetContext)
		to := runeStart(text, end+snippetContext)
		matches[i] = Match{
			Offset:  utf8.RuneCountInString(text[:match[0]]),
			Snippet: strings.Join(strings.Fields(clip(text, from, to)), " "),
		}
	}
	return matches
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
