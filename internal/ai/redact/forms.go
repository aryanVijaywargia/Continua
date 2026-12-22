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
	// about matches the name of a flag or a variable that says where a secret is or what it is
	// called, or that asks for it. where matches such a value: a path, or id=npmrc.
	about, where *regexp.Regexp
	// prose matches the rest of a text after a flag that starts with no value: the name of a
	// value, such as KEY, or a word of a sentence, before another one.
	prose *regexp.Regexp
	// listed matches the end of a text before a list of names, such as "required": in a schema.
	listed *regexp.Regexp
	// nameOf and valueOf match the keys of an object that is a name and a value.
	nameOf, valueOf *regexp.Regexp
}

func compileForms() forms {
	key := `([\w.\-]*(?:` + strings.Join(keyWords, "|") + `)[\w.\-]*)`
	const open, closed = `[bru]?\\*["']`, `\\*["']`
	return forms{
		flag:      regexp.MustCompile(`(?i)--` + key + `(?: |` + closed + `\s*,\s*)`),
		named:     regexp.MustCompile(`(?i)\b(?:name|key)(?:` + closed + `)?\s*:\s*(?:` + open + `)?` + key + `(?:` + closed + `)?\s*,?\s*(?:` + open + `)?value(?:` + closed + `)?\s*:\s*`),
		pair:      regexp.MustCompile(`(?i)[(\[]\s*` + open + key + closed + `\s*,\s*`),
		flagAlone: regexp.MustCompile(`^--[\w.\-]+$`),
		about:     regexp.MustCompile(`_(?:file|path|name|id|stdin|env|var|arn|dir|store|manager|type|policy|length|url|fd|command|cmd)$|^(?:no|ask|use)_`),
		where:     regexp.MustCompile(`^(?:(?:~|\.\.?)/|/[\w.\-]+/|(?:id|type)=)`),
		prose:     regexp.MustCompile(`^(?:[A-Z][A-Z_\-]*(?:[^\w\-]|$)|[(\[]|[a-z]+[.,:;]? +[a-z(])`),
		listed:    regexp.MustCompile(`(?:` + strings.Join(listKeys, "|") + `)\\*["']?\s*[:=]\s*$`),
		nameOf:    regexp.MustCompile(`(?i)^(?:name|key)$`),
		valueOf:   regexp.MustCompile(`(?i)^value$`),
	}
}

// listKeys are the keys of a JSON Schema whose value is a list of names.
var listKeys = []string{"required", "enum"}

// find returns the positions of the secrets in these forms in text, in order and apart.
func (f *forms) find(p *patterns, text string) [][2]int {
	var found [][2]int
	// before is the text before the match, and between is the text from the key to the value.
	type match struct {
		before, key, between, value, after string
		quoted                             bool
	}
	each := func(re *regexp.Regexp, isSecret func(m *match) bool) {
		s := &pairs{p: p, text: text}
		for _, at := range re.FindAllStringSubmatchIndex(text, -1) {
			start, end, quoted := s.value(at[1])
			if !quoted && isScheme(text[start:end]) && end < len(text) && text[end] == ' ' {
				start, end, quoted = s.value(end + 1) // Authorization, and then Bearer and the token.
			}
			if isSecret(&match{
				before: text[:at[0]], key: text[at[2]:at[3]], between: text[at[3]:at[1]],
				value: text[start:end], after: text[end:],
				// A shell and Kubernetes read a variable in quotes too.
				quoted: quoted && !strings.HasPrefix(text[start:end], "$"),
			}) {
				found = append(found, [2]int{start, end})
			}
		}
	}
	// In a list of code, such as "--password", pw, a value without quotes is a variable.
	isValue := func(m *match) bool {
		return m.quoted || !strings.Contains(m.between, ",") && !p.isCode(m.key, m.value)
	}
	each(f.flag, func(m *match) bool {
		head := m.value + m.after[:min(len(m.after), maxHead)]
		return p.isFlagSecret(m.key, m.value) && isValue(m) && (m.quoted || !f.prose.MatchString(head[:min(len(head), maxHead)]))
	})
	each(f.named, func(m *match) bool {
		return p.isSecret(p.classOfName(m.key), m.value) && isValue(m)
	})
	each(f.pair, func(m *match) bool {
		rest := strings.TrimLeft(m.after[:min(len(m.after), maxEscapes+1)], `\"'`)
		return m.quoted && (rest == "" || rest[0] == ')' || rest[0] == ']') && p.isPairSecret(m.key, m.value) &&
			!f.listed.MatchString(m.before[max(0, len(m.before)-maxHead):])
	})
	return apart(found)
}

// isScheme reports whether value is a scheme that stands before the token in the value of an
// Authorization header.
func isScheme(value string) bool {
	switch strings.ToLower(value) {
	case "bearer", "basic", "token":
		return true
	}
	return false
}

// classOfName returns the class of key as the name in a name and a value: a variable such as
// DB_PASSWORD_FILE holds no secret.
func (p *patterns) classOfName(key string) class {
	if p.forms.about.MatchString(normalKey(key)) {
		return plainKey
	}
	return p.classOf(key)
}

// isFlagSecret reports whether value, the argument after the flag --key, is a secret. In a
// sentence such as "--password is required" a word of English follows the flag.
func (p *patterns) isFlagSecret(key, value string) bool {
	switch strings.ToLower(value) {
	case "is", "to", "or", "and", "for", "in", "with", "if", "as", "was", "are", "can", "must", "will", "instead",
		"flag", "flags", "option", "options", "argument", "value", "requires", "required", "optional":
		return false
	}
	return !strings.HasPrefix(value, "-") && !p.forms.where.MatchString(value) && p.isSecret(p.classOfName(strings.TrimPrefix(key, "--")), value)
}

// isPairSecret reports whether value, after key in a list of the two, is a secret. The list
// can also hold two names, such as the required fields ["password", "email"], so the value
// must look like a secret or like a cookie.
func (p *patterns) isPairSecret(key, value string) bool {
	c := p.classOf(key)
	token := value[strings.LastIndexByte(value, ' ')+1:]
	isRandom := strings.ContainsAny(token, digits) && p.isSecret(tokenKey, token) && !columnName.MatchString(token)
	return c >= authTokenKey && p.isSecret(c, value) && (isRandom || strings.Contains(value, "="))
}

// columnName matches a name of short words, such as s3_bucket.
var columnName = regexp.MustCompile(`^[a-z][a-z0-9]{0,11}(?:_[a-z0-9]{1,12})+$`)

// blockHead matches the start of a block of text in YAML, up to its first line, and the
// indent of that line. A form feed is an escaped line break.
var blockHead = regexp.MustCompile(`^[|>][+\-\d]{0,2} *[\n\r\f]+( +)`)

// block returns the position of the block of text in YAML that opens at i: the lines with
// the indent of the first one, or more. In a string with escaped line breaks, such as JSON that
// is cut short, it ends with the string.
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
	stops := "\n\r\f"
	if strings.Contains(s.text[i:start], "\f") {
		stops += `"`
	}
	for end = start; ; {
		n := strings.IndexAny(s.text[end:], stops)
		if n < 0 {
			return start, len(s.text), true
		}
		if s.text[end+n] == '"' {
			if s.text[end+n-1] != '\\' {
				return start, end + n, true
			}
			end += n + 1
			continue
		}
		end += n
		next := strings.TrimLeft(s.text[end:], "\n\r\f")
		if !strings.HasPrefix(next, indent) {
			return start, end, true
		}
		end = len(s.text) - len(next)
	}
}
