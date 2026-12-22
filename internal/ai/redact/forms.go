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
	// metavar matches the name of a value in the help of a command, such as KEY or (optional).
	metavar *regexp.Regexp
	// variable matches a variable that a shell or Kubernetes reads in quotes too.
	variable *regexp.Regexp
	// assigned matches a name and its sign, before a value in quotes.
	assigned *regexp.Regexp
	// listed matches the end of a text before a list of names, such as "required": in a schema.
	listed *regexp.Regexp
	// nameOf and valueOf match the keys of an object that is a name and a value.
	nameOf, valueOf *regexp.Regexp
}

func compileForms() forms {
	key := `([\w.\-]*(?:` + strings.Join(keyWords, "|") + `)[\w.\-]*)`
	const open, closed = `[bru]?\\*["']`, `\\*["']`
	return forms{
		flag:      regexp.MustCompile(`(?i)--` + key + `(?:[ \t\n\f]|` + closed + `\s*,\s*)`),
		named:     regexp.MustCompile(`(?i)\b(?:name|key)(?:` + closed + `)?\s*:\s*(?:` + open + `)?` + key + `(?:` + closed + `)?\s*,?\s*(?:` + open + `)?value(?:` + closed + `)?\s*:\s*`),
		pair:      regexp.MustCompile(`(?i)[(\[]\s*` + open + key + closed + `\s*,\s*`),
		flagAlone: regexp.MustCompile(`^--[\w.\-]+$`),
		about:     regexp.MustCompile(`_(?:file|path|name|id|stdin|env|var|arn|dir|store|manager|type|policy|length|url|fd|command|cmd)$|^(?:no|ask|use)_`),
		where: regexp.MustCompile(`^(?:(?:~|\.\.?)/|/(?:app|certs|config|data|dev|etc|home|keys|mnt|opt|private|proc|root|run|secrets|srv|tmp|usr|Users|var|workspace)/|` +
			`/[\w.\-/]+\.(?:cfg|conf|crt|env|ini|json|key|pem|toml|txt|ya?ml)$|(?:id|type)=)`),
		metavar:  regexp.MustCompile(`^(?:[(\[]\D*$|(?:[A-Z]+[_\-])*(?:ARG|CREDENTIALS|FILE|ID|KEY|NAME|PASS|PASSWORD|PATH|PW|PWD|SECRET|STR|STRING|TEXT|TOKEN|VALUE|VAR)\W*$)`),
		variable: regexp.MustCompile(`^\$(?:[A-Z_][A-Z0-9_]*$|[({])`),
		listed:   regexp.MustCompile(`(?:` + strings.Join(listKeys, "|") + `)\\*["']?\s*[:=]\s*$`),
		assigned: regexp.MustCompile("^[`(]*[A-Za-z_][\\w.\\-]*[=:]$"),
		nameOf:   regexp.MustCompile(`(?i)^(?:name|key)$`),
		valueOf:  regexp.MustCompile(`(?i)^value$`),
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
			if !quoted && f.assigned.MatchString(text[start:end]) && !f.where.MatchString(text[start:end]) {
				// --secret NAME="...", and not the quote that closes a string: "--secret Zm9v="
				from, to, ok := s.quoted(end)
				if ok && from < to && strings.IndexByte(" \t\r\n\f,;:)]}", text[from]) < 0 {
					start, end, quoted = from, to, true
				}
			}
			value, key := text[start:end], text[at[2]:at[3]]
			head := value[:min(len(value), maxHead)]
			if s.opensPEM(start, end) || p.holdsRedacted(head) {
				continue
			}
			if !strings.HasSuffix(normalKey(key), "authorization") {
				// Only there the text before a placeholder is no secret, but a scheme.
				value = p.placeholder.ReplaceAllString(head, "redacted1") + value[len(head):]
			}
			isVariable := f.variable.MatchString(head) || strings.HasPrefix(head, "$") && normalKey(head[1:]) == normalKey(key)
			if isSecret(&match{
				before: text[:at[0]], key: key, between: text[at[3]:at[1]],
				value: value, after: text[end:], quoted: quoted && !isVariable,
			}) {
				found = append(found, [2]int{start, end})
			}
		}
	}
	each(f.flag, func(m *match) bool {
		switch {
		case !p.isFlagSecret(m.key, m.value):
			return false
		case m.quoted:
			return true
		case strings.Contains(m.between, ","):
			return false // A list in code: "--password", pw.
		case strings.ContainsAny(m.between, "\n\f") && (len(m.value) < 6 || !strings.ContainsAny(m.value[:min(len(m.value), maxHead)], digits)):
			return false // The next line of a text.
		}
		return !p.isCode(m.key, m.value) && !f.metavar.MatchString(m.value[:min(len(m.value), maxHead)])
	})
	each(f.named, func(m *match) bool {
		if !p.isSecret(p.classOfName(m.key), m.value) {
			return false
		}
		// Go code: {name: "secret", value: applicationSecret}.
		head := m.value[:min(len(m.value), maxHead)]
		isField := strings.Contains(m.between, ",") && strings.ContainsAny(m.between[:1], `\"'`) &&
			p.path.MatchString(strings.TrimRight(head, ")]}.`")) && !strings.ContainsAny(head, digits)
		return m.quoted || !isField && !p.isCode(m.key, m.value)
	})
	each(f.pair, func(m *match) bool {
		rest := strings.TrimLeft(m.after[:min(len(m.after), maxEscapes+1)], `\"'`)
		return m.quoted && (rest == "" || rest[0] == ')' || rest[0] == ']') && p.isPairSecret(m.key, m.value) &&
			!f.listed.MatchString(m.before[max(0, len(m.before)-maxHead):])
	})
	return apart(found)
}

// holdsRedacted reports whether another rule found the secret in value: the value is a
// placeholder, or one stands after a name or in a URL.
func (p *patterns) holdsRedacted(value string) bool {
	at := p.placeholder.FindStringIndex(value)
	if at == nil {
		return false
	}
	before := strings.TrimLeft(value[:at[0]], "`(<")
	return before == "" || strings.HasSuffix(before, "=") || strings.Contains(before, "://")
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
		"it", "a", "an", "the", "this", "should", "has", "may", "takes", "arg", "args", "when", "from", "by", "on", "at", "be", "not", "via", "without", "which", "that", "then", "you", "force",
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
	isName := columnName.MatchString(token) || p.classOf(token) != plainKey && !strings.ContainsAny(token, digits)
	return c >= authTokenKey && p.isSecret(c, value) && (p.isSecret(tokenKey, token) && !isName || strings.Contains(value, "="))
}

// columnName matches a name of short words, such as s3_bucket, line_2 or emailVerified.
var columnName = regexp.MustCompile(`^(?:[a-z]{1,12}\d?(?:_(?:[a-z]{1,12}\d?|\d))+|[a-z]{2,14}(?:[A-Z][a-z]{2,14})+)$`)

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
