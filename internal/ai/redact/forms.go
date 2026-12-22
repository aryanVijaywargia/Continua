package redact

import (
	"regexp"
	"strings"
)

// forms match a secret whose key is not right before a sign: the value of a flag
// (--password hunter2), and a header or a variable as a name and a value
// ({"name": "X-Api-Key", "value": "..."}) or as a pair (("Cookie", "sid=...")). Group 1 is
// the key, and the value starts where the match ends.
type forms struct {
	flag, named, pair *regexp.Regexp
	// flagAlone is a whole string that is a flag, such as an item of a list of arguments.
	flagAlone *regexp.Regexp
	// about matches the name of a flag that says where a secret is or what it is called.
	about *regexp.Regexp
	// nameOf and valueOf match the keys of an object that is a name and a value.
	nameOf, valueOf *regexp.Regexp
}

func compileForms() forms {
	key := `([\w.\-]*(?:` + strings.Join(keyWords, "|") + `)[\w.\-]*)`
	const open, closed = `[bru]?\\*["']`, `\\*["']`
	return forms{
		flag:      regexp.MustCompile(`(?i)--` + key + `(?:\s+|` + closed + `\s*,\s*)`),
		named:     regexp.MustCompile(`(?i)\b(?:name|key)(?:` + closed + `)?\s*:\s*(?:` + open + `)?` + key + `(?:` + closed + `)?\s*,?\s*(?:` + open + `)?value(?:` + closed + `)?\s*:\s*`),
		pair:      regexp.MustCompile(`(?i)[(\[]\s*` + open + key + closed + `\s*,\s*`),
		flagAlone: regexp.MustCompile(`^--[\w.\-]+$`),
		about:     regexp.MustCompile(`_(?:file|path|name|id|stdin|env|var|arn|dir|store|manager|type|policy|length|url)$`),
		nameOf:    regexp.MustCompile(`(?i)^(?:name|key)$`),
		valueOf:   regexp.MustCompile(`(?i)^value$`),
	}
}

// find returns the positions of the secrets in these forms in text, in order and apart.
func (f *forms) find(p *patterns, text string) [][2]int {
	var found [][2]int
	each := func(re *regexp.Regexp, isSecret func(s *pairs, key string, at int) bool) {
		s := &pairs{p: p, text: text}
		for _, match := range re.FindAllStringSubmatchIndex(text, -1) {
			at := match[1]
			if isSecret(s, text[match[2]:match[3]], at) {
				start, end, _ := s.value(at)
				found = append(found, [2]int{start, end})
			}
		}
	}
	each(f.flag, func(s *pairs, key string, at int) bool {
		start, end, quoted := s.value(at)
		// A shell reads a variable in quotes too.
		quoted = quoted && text[start:min(start+1, end)] != "$"
		return p.isFlagSecret(key, text[start:end]) && (quoted || !p.isCode(key, text[start:end]))
	})
	each(f.named, func(s *pairs, key string, at int) bool {
		start, end, quoted := s.value(at)
		return p.isSecret(p.classOf(key), text[start:end]) && !s.opensList(at) && (quoted || !p.isCode(key, text[start:end]))
	})
	each(f.pair, func(s *pairs, key string, at int) bool {
		start, end, quoted := s.value(at)
		rest := strings.TrimLeft(text[end:min(len(text), end+maxEscapes+1)], `\"'`)
		return quoted && (rest == "" || rest[0] == ')' || rest[0] == ']') && p.isPairSecret(key, text[start:end])
	})
	return apart(found)
}

// isFlagSecret reports whether value, the argument after the flag --key, is a secret. In a
// sentence such as "--password is required" a word of English follows the flag.
func (p *patterns) isFlagSecret(key, value string) bool {
	switch strings.ToLower(value) {
	case "is", "to", "or", "and", "for", "in", "with", "if", "as", "was", "are", "can", "must", "will", "instead",
		"flag", "flags", "option", "argument", "value", "requires", "required", "optional":
		return false
	}
	return !strings.HasPrefix(value, "-") && p.isSecret(p.classOf(key), value) && !p.forms.about.MatchString(normalKey(key))
}

// isPairSecret reports whether value, after key in a list of the two, is a secret. The list
// can also hold two names, such as the required fields ["password", "email"], so the value
// must look like a secret or like a cookie.
func (p *patterns) isPairSecret(key, value string) bool {
	c := p.classOf(key)
	token := value[strings.LastIndexByte(value, ' ')+1:]
	return c >= authTokenKey && p.isSecret(c, value) && (p.isSecret(tokenKey, token) || strings.Contains(value, "="))
}

// blockHead matches the start of a block of text in YAML, up to its first line, and the
// indent of that line. A form feed is an escaped line break.
var blockHead = regexp.MustCompile(`^[|>][+\-\d]{0,2} *[\n\r\f]+( +)`)

// block returns the position of the block of text in YAML that opens at i: the lines with
// the indent of the first one, or more.
func (s *pairs) block(i int) (start, end int, ok bool) {
	head := blockHead.FindStringSubmatchIndex(s.text[i:min(len(s.text), i+maxHead)])
	if head == nil {
		return 0, 0, false
	}
	indent := s.text[i+head[2] : i+head[3]]
	line := s.text[strings.LastIndexAny(s.text[:i], "\n\r\f")+1 : i]
	if len(indent) <= len(line)-len(strings.TrimLeft(line, " ")) {
		return 0, 0, false // The key has no value, and the next key follows.
	}
	start = i + head[1]
	for end = start; ; {
		n := strings.IndexAny(s.text[end:], "\n\r\f")
		if n < 0 {
			return start, len(s.text), true
		}
		end += n
		next := strings.TrimLeft(s.text[end:], "\n\r\f")
		if !strings.HasPrefix(next, indent) {
			return start, end, true
		}
		end = len(s.text) - len(next)
	}
}
