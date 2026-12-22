package redact

import (
	"regexp"
	"slices"
	"strings"
)

// pairs finds the secrets after a key in text that is no JSON document: password=...,
// "password": "..." in JSON that is cut short or quoted in a log line, and 'password': '...'
// as Python prints a dict.
type pairs struct {
	p    *patterns
	text string
	// found are the positions of the secrets.
	found [][2]int
	// wordEnd and listEnd are the ends of the last unquoted value and of the last object or
	// array. A key inside one does not read it again, so the time stays linear.
	wordEnd, listEnd int
	// encodedAt is the next encoded & or quote after the last value that asked for it.
	encodedAt int
}

// findPairs returns the positions of the secrets after a key in text, in order and apart.
func findPairs(p *patterns, text string) [][2]int {
	s := pairs{p: p, text: text}
	for at := 0; ; {
		match := p.pair.FindStringSubmatchIndex(text[at:])
		if match == nil {
			break
		}
		key, sign := text[at+match[2]:at+match[3]], text[at+match[4]:at+match[5]]
		if start := at + match[2]; start > 0 && text[start-1] == '%' {
			// The end of %26, before a key in an encoded query.
			if rest := key[min(len(key), 2):]; p.classOf(rest) >= p.classOf(key) {
				key = rest
			}
		}
		at += match[1]
		c := p.classOf(key)
		if c == plainKey || sign == "::" {
			continue
		}
		if start, end, ok := s.block(at); ok {
			// A block that is no secret can hold keys, such as the file under config-secret: |
			// A PEM block with another indent goes on after the YAML block: leave it to its rule.
			if i := strings.LastIndex(text[start:end], pemBegin); i >= 0 && pemHead.MatchString(text[start+i:end]) {
				end = start + i
			}
			if p.isSecret(c, text[start:end]) && strings.ContainsFunc(text[start:end], func(r rune) bool { return !isPunct(r) }) {
				s.found = append(s.found, [2]int{start, end})
				at = end
			}
			continue
		}
		if sign != "=>" && s.opensList(at) {
			if at >= s.listEnd {
				s.listEnd = s.list(at, c)
			}
			continue
		}
		start, end, quoted := s.value(at)
		if sign[0] == '%' {
			end = s.encodedEnd(start, end)
			head := text[start:min(end, start+maxHead)]
			_, _, isName := s.assigned(start, end)
			isPEM := quoted && strings.Contains(head, pemBegin) || !quoted && strings.HasSuffix(head, pemBegin)
			if isName || isPEM || urlInside.MatchString(head) || p.placeholder.MatchString(head) {
				continue // No part of an encoded query: the later rules read all of it, or did.
			}
		}
		at = start
		if s.opensPEM(start, end) {
			continue // The rule for PEM blocks reads all its lines.
		}
		if end < len(text) && text[end] == ' ' && p.startsRedacted(text[end+1:]) {
			continue // The scheme of an Authorization header.
		}
		isCode := !quoted && (strings.HasPrefix(sign, "==") || p.isCode(key, text[start:end]))
		if p.isSecret(c, text[start:end]) && !isCode {
			s.found = append(s.found, [2]int{start, end})
			at = end
		}
	}
	// A key inside a list finds its value for the second time.
	return apart(s.found)
}

const pemBegin = "-----BEGIN"

// pemHead matches a first line of a PEM block with nothing after it.
var pemHead = regexp.MustCompile(`^-{5}BEGIN [A-Z0-9 ]+-{5}\s*$`)

// urlInside matches a URL with a password after another character than those of a name.
var urlInside = regexp.MustCompile(`\W[a-zA-Z][a-zA-Z0-9+.\-]*://[^\s/:@"\\]+:[^\s/@"\\]`)

// assigned returns the position of the value in quotes after the name from start to end, as in
// --secret NAME="...". It takes no quote that closes a string, as in "--secret Zm9v=".
func (s *pairs) assigned(start, end int) (from, to int, ok bool) {
	if end-start > maxHead || !s.p.forms.assigned.MatchString(s.text[start:end]) {
		return 0, 0, false
	}
	from, to, ok = s.quoted(end)
	return from, to, ok && from < to && strings.IndexByte(" \t\r\n\f,;:)]}", s.text[from]) < 0
}

// opensPEM reports whether the value from start to end is only the start of a PEM block with
// more lines. One that is cut short on its line is a value like others.
func (s *pairs) opensPEM(start, end int) bool {
	value := strings.TrimLeft(s.text[start:min(end, start+maxHead)], " `(")
	return value == pemBegin || end < len(s.text) && s.text[end] == '\n' && pemHead.MatchString(value)
}

// apart sorts found and removes each position that overlaps the one before it.
func apart(found [][2]int) [][2]int {
	slices.SortFunc(found, func(a, b [2]int) int { return a[0] - b[0] })
	end := 0
	return slices.DeleteFunc(found, func(at [2]int) bool {
		if at[0] < end {
			return true
		}
		end = at[1]
		return false
	})
}

// encodedEnd returns where the value from start to end of a URL-encoded query ends: at a %26,
// which is an encoded &, or at an encoded quote.
func (s *pairs) encodedEnd(start, end int) int {
	if start >= s.encodedAt {
		s.encodedAt = len(s.text)
		if at := encodedMark.FindStringIndex(s.text[start:]); at != nil {
			s.encodedAt = start + at[0]
		}
	}
	return min(end, s.encodedAt)
}

var encodedMark = regexp.MustCompile(`%2[267]`)

// value returns the position of the value that starts at i, without its quotes.
func (s *pairs) value(i int) (start, end int, quoted bool) {
	for prefix := 0; prefix <= 2; prefix++ { // b'...' and rb'...' in Python.
		if start, end, ok := s.quoted(i + prefix); ok {
			return start, end, true
		}
		if i+prefix == len(s.text) || !isASCIILetter(s.text[i+prefix]) {
			break
		}
	}
	if i >= s.wordEnd {
		s.wordEnd = len(s.text)
		if n := strings.IndexAny(s.text[i:], " \t\r\n\f&\"'\\,;"); n >= 0 {
			s.wordEnd = i + n
		}
	}
	return i, s.wordEnd, false
}

func isASCIILetter(b byte) bool { return 'a' <= b|0x20 && b|0x20 <= 'z' }

// maxEscapes is the most backslashes before a quote that quoted reads: 7 are JSON in a JSON
// string in a JSON string in a JSON string.
const maxEscapes = 7

// quoted returns the position of the text in the quotes that open at i. The quotes can have
// backslashes, as in a JSON string that holds JSON. The end of the line or of the text also
// ends it: the text can be cut short.
func (s *pairs) quoted(i int) (start, end int, ok bool) {
	escapes := 0
	for i < len(s.text) && s.text[i] == '\\' && escapes < maxEscapes {
		i++
		escapes++
	}
	if i == len(s.text) || s.text[i] != '"' && s.text[i] != '\'' {
		return 0, 0, false
	}
	start = i + 1
	run := 0 // The backslashes before end.
	for end = start; end < len(s.text) && s.text[end] != '\n'; end++ {
		if s.text[end] == '\\' {
			run++
			continue
		}
		// A quote inside the text has more backslashes than the ones around it.
		if s.text[end] == s.text[i] && (run < escapes || run%(2*(escapes+1)) == escapes) {
			return start, end - min(run, escapes), true
		}
		run = 0
	}
	return start, end, true
}

// opensList reports whether an object or an array of quoted strings, numbers or lists opens
// at i. Other text in brackets, such as [PAD], is a value.
func (s *pairs) opensList(i int) bool {
	if i == len(s.text) || s.text[i] != '{' && s.text[i] != '[' {
		return false
	}
	rest := strings.TrimLeft(s.text[i+1:], " \t\r\n\f\\")
	return rest != "" && strings.IndexByte(`"'{[-`+digits, rest[0]) >= 0
}

// list finds the secrets in the object or array that opens at i, under a key of the class c,
// and returns where it ends. It reads JSON and Python, and the strings and numbers of other
// code.
func (s *pairs) list(i int, c class) int {
	open := []class{c}
	next := c // The class of the next value.
	for i++; i < len(s.text) && len(open) > 0; {
		start, end, ok := s.quoted(i)
		switch {
		case ok:
			for i = end; i < len(s.text) && s.text[i] == '\\'; {
				i++
			}
			i = min(i+1, len(s.text))
			after := strings.TrimLeft(s.text[i:], " \t\r\n\f")
			if strings.HasPrefix(after, ":") {
				next = s.p.classInside(open[len(open)-1], s.text[start:end])
				i = len(s.text) - len(after)
				continue
			}
		case strings.IndexByte(digits, s.text[i]) >= 0:
			start = i
			for i < len(s.text) && strings.IndexByte(digits+".eE+-", s.text[i]) >= 0 {
				i++
			}
			end = i
		case isASCIILetter(s.text[i]):
			for i < len(s.text) && (isASCIILetter(s.text[i]) || s.text[i] == '_' || strings.IndexByte(digits, s.text[i]) >= 0) {
				i++
			}
			continue
		default:
			switch s.text[i] {
			case '{', '[':
				open = append(open, next)
			case '}', ']':
				open = open[:len(open)-1]
			case ',':
				next = open[len(open)-1]
			}
			i++
			continue
		}
		if s.p.isSecret(next, s.text[start:end]) {
			s.found = append(s.found, [2]int{start, end})
		}
	}
	return i
}
