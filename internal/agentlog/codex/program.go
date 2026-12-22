package codex

import (
	"regexp"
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
}

var (
	toolCall = regexp.MustCompile(`\btools\s*\.\s*((?:[A-Za-z_$][\w$]*\s*\.\s*)*)([A-Za-z_$][\w$]*)\s*\(`)
	// A loop can make the same call several times, and other uses hide which tool it is.
	manyCalls = regexp.MustCompile(`\b(for|while)\s*\(|\.(map|forEach|flatMap|reduce)\s*\(|\btools\s*(\[|[^\s.\w])|[=,(]\s*tools\b\s*[^\s.]`)
	property  = regexp.MustCompile(`^\s*["']?([A-Za-z_]\w*)["']?\s*:\s*`)
	sessionID = regexp.MustCompile(`\bsession_id\s*:\s*(\d+)`)
)

func parseProgram(source string) program {
	code, texts := splitTexts(source)
	calls := toolCall.FindAllStringSubmatchIndex(code, -1)
	if len(calls) != 1 || manyCalls.MatchString(code) {
		return program{}
	}
	call := calls[0]
	group := strings.TrimRight(code[call[2]:call[3]], " \t\r\n.")
	p := program{tool: toolName(group, code[call[4]:call[5]])}
	switch p.tool {
	case "exec_command":
		p.line = argumentsOf(source, code, call[1], texts).Cmd
	case "apply_patch":
		if len(texts) > 0 {
			p.title = patchTitle(texts[0].value)
		}
	case "write_stdin":
		if id := sessionID.FindStringSubmatch(code[call[1]:]); id != nil {
			p.session = id[1]
		}
	default:
		args := argumentsOf(source, code, call[1], texts)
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
			// The name can be quoted, and code has no quoted text.
			if key := property.FindStringSubmatch(source[i:]); key != nil {
				if to := named[key[1]]; to != nil {
					*to = literalAt(code, i+len(key[0]), texts)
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
	for i := range texts {
		if texts[i].start != at {
			continue
		}
		rest := strings.TrimLeft(code[texts[i].end:], " \t\r\n")
		if texts[i].ok && (strings.HasPrefix(rest, ",") || strings.HasPrefix(rest, "}")) {
			return texts[i].value
		}
	}
	return ""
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
			end := i + strings.IndexByte(source[i:]+"\n", '\n')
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
		case c == '/' && beforePattern.Match(out[max(0, i-200):i]):
			end := patternEnd(source, i)
			blank(i, end)
			i = end
		default:
			i++
		}
	}
	return string(out), texts
}

// beforePattern is what comes before a regular expression, and never before a division.
var beforePattern = regexp.MustCompile(`(^|[(,=:\[!&|?{};+\n]|=>|\b(return|typeof|case|in|of))\s*$`)

// patternEnd returns the end of the regular expression that starts at the offset, or the one
// after the offset when its line does not end it.
func patternEnd(source string, start int) int {
	inClass := false
	for i := start + 1; i < len(source) && source[i] != '\n'; i++ {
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
func readText(source string, start int) text {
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
			i += 2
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
