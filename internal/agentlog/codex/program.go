package codex

import (
	"cmp"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// Newer models have one tool, exec, and call the others from a short JavaScript program. Most
// programs call one, and then the step is that call.

// program is what the reader understands of such a program.
type program struct {
	// tool is the only tool that the program calls, or "" when it calls none or several.
	tool string
	// line is the shell command of that call, or "" when the program computes it.
	line string
	// title says what another call is about, or is "".
	title string
	// session is the running command that the call writes to or waits for, or "".
	session string
	proof   proof
}

// proof is what the end of a program says about its only call. The zero value is that it says
// nothing.
type proof struct {
	// Prints is true when the program prints what the call returned, whole and unchanged.
	// Another printed text can look the same and be from the command.
	Prints bool `json:"prints,omitempty"`
	// Returns is true when a program without an error made the call, and got a result from it.
	Returns bool `json:"returns,omitempty"`
	// Fails is true when no error comes from the program's own words.
	Fails bool `json:"fails,omitempty"`
}

var (
	toolCall = regexp.MustCompile(`\btools\s*\.\s*((?:[A-Za-z_$][\w$]*\s*\.\s*)*)([A-Za-z_$][\w$]*)\s*\(`)
	anyTools = regexp.MustCompile(`\btools\b`)
	// loop can make the call after it several times.
	loop     = regexp.MustCompile(`\b(?:for|while|do)\b`)
	property = regexp.MustCompile(`^\s*["']?([A-Za-z_]\w*)["']?\s*:\s*`)
	// unnamed is a part of an object that can set any field of it.
	unnamed = regexp.MustCompile(`^\s*(?:\.{3}|\[)`)
	number  = regexp.MustCompile(`^(\d+)\s*[,}]`)
)

func parseProgram(source string) program {
	code, texts := splitTexts(source)
	calls := toolCall.FindAllStringSubmatchIndex(code, -1)
	// Any other use of the tools can be a second call.
	if len(calls) != 1 || len(anyTools.FindAllStringIndex(code, 2)) != 1 {
		return program{}
	}
	call := calls[0]
	if loop.MatchString(code[:call[0]]) || inFunction(code, call[0]) {
		return program{}
	}
	group := strings.TrimRight(code[call[2]:call[3]], " \t\r\n.")
	p := program{tool: toolName(group, code[call[4]:call[5]]), proof: proofOf(code, call[0], callEnd(code, call[1], texts))}
	args := argumentsOf(source, code, call[1], texts)
	switch p.tool {
	case "exec_command":
		p.line = args.Cmd
	case "apply_patch":
		if len(texts) > 0 {
			p.title = patchTitle(texts[0].value)
		}
	case "write_stdin":
		p.session = numberOf(args.SessionID)
	default:
		p.title = args.title()
	}
	return p
}

// toolName returns the name of a tool. Only those of an MCP server need the name of the group.
func toolName(group, name string) string {
	if !strings.HasPrefix(group, "mcp__") {
		return name
	}
	return strings.TrimRight(group, "_") + "__" + strings.TrimLeft(name, "_")
}

// text is a string literal of a program. ok is false for one that is not known before the
// program runs.
type text struct {
	start, end int
	value      string
	ok         bool
	// parts are the places of the code in a template.
	parts []span
}

// argumentsOf returns the literals in the object at the offset from.
func argumentsOf(source, code string, from int, texts []text) arguments {
	var args arguments
	named := map[string]*string{
		"cmd": &args.Cmd, "path": &args.Path, "query": &args.Query, "pattern": &args.Pattern, "url": &args.URL,
		"task_name": &args.TaskName, "title": &args.Title, "text": &args.Text,
	}
	rest := strings.TrimLeft(code[from:], " \t\r\n")
	if !strings.HasPrefix(rest, "{") {
		return args
	}
	depth := 0
	first := true
	for i := len(code) - len(rest) + 1; i < len(code); i++ {
		if first && depth == 0 {
			first = false
			if unnamed.MatchString(code[i:]) {
				return arguments{}
			}
			// The name can be quoted, and code has no quoted text.
			if key := property.FindStringSubmatch(source[i:]); key != nil {
				at := i + len(key[0])
				if to := named[key[1]]; to != nil {
					*to = literalAt(code, at, texts)
				}
				if key[1] == "session_id" {
					args.SessionID = nil
					if id := number.FindStringSubmatch(code[at:]); id != nil {
						args.SessionID = json.RawMessage(id[1])
					}
				}
			}
		}
		switch code[i] {
		case '{', '(', '[':
			depth++
		case '}', ')', ']':
			depth--
			if depth < 0 {
				return args
			}
		case ',':
			first = true
		}
	}
	return args
}

// literalAt returns the literal at the offset, when it is the whole value.
func literalAt(code string, at int, texts []text) string {
	i, found := slices.BinarySearchFunc(texts, at, func(t text, at int) int { return cmp.Compare(t.start, at) })
	if !found || !texts[i].ok {
		return ""
	}
	rest := strings.TrimLeft(code[texts[i].end:], " \t\r\n")
	if !strings.HasPrefix(rest, ",") && !strings.HasPrefix(rest, "}") {
		return ""
	}
	return texts[i].value
}

// splitTexts returns the program with spaces in the place of its string literals and its
// comments, and the literals.
func splitTexts(source string) (code string, texts []text) {
	out := []byte(source)
	blank := func(from, to int) {
		for i := from; i < to; i++ {
			if out[i] != '\n' {
				out[i] = ' '
			}
		}
	}
	for i := 0; i < len(source); {
		switch c := source[i]; {
		case strings.HasPrefix(source[i:], "//"):
			line, _, _ := strings.Cut(source[i:], "\n")
			end := i + len(line)
			blank(i, end)
			i = end
		case strings.HasPrefix(source[i:], "/*"):
			end := len(source)
			if n := strings.Index(source[i+2:], "*/"); n >= 0 {
				end = i + 2 + n + 2
			}
			blank(i, end)
			i = end
		case c == '"' || c == '\'' || c == '`':
			t := readText(source, i)
			// A call can be in a template, so a text that is not known stays visible.
			if t.ok {
				blank(t.start, t.end)
			}
			texts = append(texts, t)
			i = t.end
		case c == '/' && startsPattern(string(out[max(0, i-nearby):i])):
			end := patternEnd(source, i)
			blank(i, end)
			i = end
		default:
			i++
		}
	}
	return string(out), texts
}

var wordBeforePattern = regexp.MustCompile(`\b(?:return|typeof|case|in|of)$`)

// startsPattern reports whether a slash after this code starts a regular expression. It does
// not after a value, where it divides.
func startsPattern(before string) bool {
	code := strings.TrimRight(before, " \t\r\n\f")
	if code == "" || strings.Contains(before[len(code):], "\n") || strings.IndexByte("(,=:[!&|?{};+", code[len(code)-1]) >= 0 {
		return true
	}
	return strings.HasSuffix(code, "=>") || wordBeforePattern.MatchString(code[max(0, len(code)-10):])
}

// maxPattern is how long a regular expression can be.
const maxPattern = 500

// patternEnd returns the end of the regular expression that starts at the offset, or the one
// after the offset when its line does not end it.
func patternEnd(source string, start int) int {
	inClass := false
	for i := start + 1; i < min(len(source), start+maxPattern) && source[i] != '\n'; i++ {
		switch source[i] {
		case '\\':
			i++
		case '[':
			inClass = true
		case ']':
			inClass = false
		case '/':
			if !inClass {
				return i + 1
			}
		}
	}
	return start + 1
}

// readText reads the string literal that starts at the offset.
func readText(source string, start int) text { return readNested(source, start, 0) }

// readNested reads a string literal in the code of depth templates.
func readNested(source string, start, depth int) text {
	quote := source[start]
	t := text{start: start, ok: true}
	var value strings.Builder
	i := start + 1
	for i < len(source) && source[i] != quote {
		switch {
		case source[i] == '\\' && i+1 < len(source):
			n := unescape(&value, source[i+1:])
			if n == 0 {
				t.ok = false
				n = 1
			}
			i += 1 + n
		case quote == '`' && strings.HasPrefix(source[i:], "${"):
			t.ok = false
			end := partEnd(source, i+2, depth+1)
			t.parts = append(t.parts, span{i + 2, end})
			i = end + 1
		default:
			value.WriteByte(source[i])
			i++
		}
	}
	if i >= len(source) {
		return text{start: start, end: len(source)}
	}
	t.end, t.value = i+1, value.String()
	return t
}

// partEnd returns the place of the brace that ends the code in a template, or the end.
func partEnd(source string, from, depth int) int {
	if depth > maxDepth {
		return len(source)
	}
	braces := 0
	for i := from; i < len(source); i++ {
		switch c := source[i]; {
		case strings.HasPrefix(source[i:], "//"):
			line, _, _ := strings.Cut(source[i:], "\n")
			i += len(line)
		case strings.HasPrefix(source[i:], "/*"):
			comment, _, _ := strings.Cut(source[i+2:], "*/")
			i += len("/*") + len(comment) + 1
		case c == '"' || c == '\'' || c == '`':
			i = readNested(source, i, depth).end - 1
		case c == '/' && startsPattern(source[max(from, i-nearby):i]):
			i = patternEnd(source, i) - 1
		case c == '{':
			braces++
		case c == '}' && braces == 0:
			return i
		case c == '}':
			braces--
		}
	}
	return len(source)
}

// codePoint is the long form of a character in a string.
var codePoint = regexp.MustCompile(`^u\{([0-9a-fA-F]{1,6})\}`)

// hexAt reads the hexadecimal digits at the offset.
func hexAt(text string, from, digits int) (rune, bool) {
	if len(text) < from+digits {
		return 0, false
	}
	code, err := strconv.ParseUint(text[from:from+digits], 16, 32)
	return rune(code), err == nil
}

// unescape writes what comes after a backslash, and returns how many bytes that took, or 0 for
// an escape that it does not know.
func unescape(to *strings.Builder, rest string) int {
	simple := map[byte]string{'n': "\n", 't': "\t", 'r': "\r", 'b': "\b", 'f': "\f", 'v': "\v", '0': "\x00", '\n': ""}
	switch c := rest[0]; c {
	case 'x':
		code, ok := hexAt(rest, 1, 2)
		if !ok {
			return 0
		}
		to.WriteRune(code)
		return 3
	case 'u':
		if long := codePoint.FindStringSubmatch(rest); long != nil {
			code, _ := strconv.ParseUint(long[1], 16, 32) // The pattern has only digits.
			to.WriteRune(rune(code))
			return len(long[0])
		}
		code, ok := hexAt(rest, 1, 4)
		if !ok {
			return 0
		}
		if utf16.IsSurrogate(code) { // Two of them are one character.
			second, ok := hexAt(rest, 7, 4)
			code = utf16.DecodeRune(code, second)
			if !ok || rest[5:7] != `\u` || code == utf8.RuneError {
				return 0
			}
			to.WriteRune(code)
			return 11
		}
		to.WriteRune(code)
		return 5
	default:
		if s, ok := simple[c]; ok {
			to.WriteString(s)
		} else {
			to.WriteByte(c)
		}
		return 1
	}
}
