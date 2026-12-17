// Package redact replaces secrets and personal data in text before the text goes to a
// model. It backs the "Redact secrets and PII" setting, which is on by default.
//
// Secrets: API keys (sk-, sk-ant-, Stripe sk_live_ and sk_test_, AKIA and ASIA, ghp_ and
// the other GitHub token prefixes, AIza, xox), JWTs, PEM blocks, bearer and basic
// credentials, URL passwords, and the values of keys named like password, secret, token
// or api_key, in JSON, in Python dicts, and in key=value and key: value pairs. Personal
// data: email addresses, phone numbers, and card numbers that pass the Luhn check.
//
// Each value becomes a placeholder such as [SECRET_3] or [EMAIL_1], the same one each
// time the value comes back, so the model can still tell two values apart.
//
// A JSON document is redacted value by value: each string is decoded, redacted (a
// string that holds JSON is redacted as JSON) and encoded again, so the result stays
// valid JSON. A key changes only when it holds a secret itself. Other text is redacted as
// it is, and a match never starts inside an escape such as \n, so a log line with escaped
// JSON in it keeps its escapes.
//
// Redaction is best effort: a secret in free text that no pattern knows goes through.
package redact

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// kind names what a placeholder stands for.
type kind string

const (
	secret kind = "SECRET"
	email  kind = "EMAIL"
	phone  kind = "PHONE"
	card   kind = "CARD"
)

// The words that make a key name a secret. Any value under a strong key is a secret;
// a value under a token key is one only when it has a letter, so token counts such as
// max_tokens=4096 stay.
const (
	strongWords = `password|passwd|passphrase|secret|api[_\-]?key|access[_\-]?key|private[_\-]?key|credential|authorization`
	tokenWords  = `token`
	// keyName matches a whole key that holds one of the words.
	keyName = `[a-z0-9_.\-]*(?:` + strongWords + `|` + tokenWords + `)[a-z0-9_.\-]*`
)

// rule is one pattern. group is the submatch that holds the value to replace: 0 for the
// whole match. keyGroup, when set, is the submatch that holds the key of a key-value
// rule, and the value is replaced only when secretPair accepts the pair. valid, when
// set, keeps a match that it rejects. digits marks a rule for numbers, which does not look
// into a decimal fraction. words, when set, are in lower case, and each match
// holds one of them: a text without them skips the rule, which takes most of the time of a
// text with no secrets.
type rule struct {
	words    []string
	kind     kind
	re       *regexp.Regexp
	group    int
	keyGroup int
	valid    func(string) bool
	digits   bool
}

type patterns struct {
	// text are the rules, in order, each run on the output of the one before. The key
	// rules come first, so a value they replace whole keeps one placeholder when a later
	// rule, such as the JWT rule, finds the same value elsewhere.
	text      []rule
	secretKey *regexp.Regexp
	strongKey *regexp.Regexp
	// placeholder matches what a Redactor writes in place of a value.
	placeholder *regexp.Regexp
	// fraction matches a number with a long fraction, such as 0.5454545454545454.
	fraction *regexp.Regexp
}

// compiled holds the patterns. They compile on first use, so a server that never
// redacts never compiles them.
var compiled = sync.OnceValue(func() *patterns {
	// keyName has one of these.
	keyWords := []string{"pass", "secret", "key", "credential", "authorization", "token"}
	return &patterns{
		secretKey:   regexp.MustCompile(`(?i)` + strongWords + `|` + tokenWords),
		strongKey:   regexp.MustCompile(`(?i)` + strongWords),
		placeholder: regexp.MustCompile(fmt.Sprintf(`\[(?:%s|%s|%s|%s)_\d+\]`, secret, email, phone, card)),
		// A card number with spaces or dashes has at most 6 digits in a row.
		fraction: regexp.MustCompile(`\b\d+\.\d{7,}(?:[eE][+\-]?\d+)?\b`),
		text: []rule{
			// "password": "...", the same inside a JSON string where the quotes are \", and
			// 'password': '...' as Python prints a dict. The JSON path handles whole JSON
			// documents; these catch JSON cut short or quoted in a log line.
			{kind: secret, re: regexp.MustCompile(`(?i)"(` + keyName + `)"\s*:\s*"((?:[^"\\]|\\.)*)"`), keyGroup: 1, group: 2},
			{kind: secret, re: regexp.MustCompile(`(?i)\\"(` + keyName + `)\\"\s*:\s*\\"((?:[^"\\]|\\[^"])*)\\"`), keyGroup: 1, group: 2},
			{kind: secret, re: regexp.MustCompile(`(?i)'(` + keyName + `)'\s*:\s*'([^'\\]*)'`), keyGroup: 1, group: 2},
			{kind: secret, words: []string{"-----begin"}, re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----(?:[^"\\]|\\[^"])*?-----END [A-Z0-9 ]+-----`)},
			{kind: secret, words: []string{"eyj"}, re: regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`)},
			{kind: secret, words: []string{"://"}, re: regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.\-]*://[^\s/:@"\\]+:([^\s/@"\\]+)@`), group: 1},
			{kind: secret, words: []string{"bearer"}, re: regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9\-._~+/]{16,}=*)`), group: 1},
			{kind: secret, words: []string{"authorization"}, re: regexp.MustCompile(`(?i)\bauthorization["']?\s*[:=]\s*["']?basic\s+([A-Za-z0-9+/]{8,}={0,2})`), group: 1},
			// password=..., api_key: ... in env lines, headers, logs and query strings.
			{kind: secret, words: keyWords, re: regexp.MustCompile(`(?i)\b(` + keyName + `)\s*[:=]\s*["']?([^\s&"'\\,;]+)`), keyGroup: 1, group: 2},
			{kind: secret, words: []string{"sk-", "sk_", "rk_", "akia", "asia", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "aiza", "xox"},
				re: regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_\-]{16,}|[sr]k_(?:live|test)_[0-9A-Za-z]{16,}|(?:AKIA|ASIA)[0-9A-Z]{16}\b|` +
					`gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,}|AIza[0-9A-Za-z_\-]{35}|xox[abprs]-[A-Za-z0-9\-]{10,})`)},
			{kind: email, words: []string{"@"}, re: regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,}\b`), valid: notGitRemote},
			{kind: card, digits: true, re: regexp.MustCompile(`\b(?:\d[ \-]?){12,18}\d\b`), valid: luhnCard},
			{kind: phone, digits: true, re: regexp.MustCompile(`(?:\+\d{1,3}[\s.\-]?)?(?:\(\d{3}\)|\b\d{3})[\s.\-]\d{3}[\s.\-]\d{4}\b|` +
				`\+[1-9](?:[\s.\-]?\d){7,14}\b`)},
		},
	}
})

// Redactor replaces secrets and personal data with placeholders that stay stable for
// its life: use one per run. It is safe for concurrent use.
type Redactor struct {
	mu sync.Mutex
	// placeholders maps each replaced value to its placeholder.
	placeholders map[string]string
	// issued holds every placeholder given out, so no rule replaces one.
	issued map[string]bool
	counts map[kind]int
}

// New returns a Redactor whose placeholders count from 1.
func New() *Redactor {
	return &Redactor{placeholders: map[string]string{}, issued: map[string]bool{}, counts: map[kind]int{}}
}

// Redact returns text with each secret and each piece of personal data replaced.
func (r *Redactor) Redact(text string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.redact(text)
}

func (r *Redactor) redact(text string) string {
	if trimmed := strings.TrimSpace(text); (strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")) &&
		json.Valid([]byte(trimmed)) {
		return r.redactJSON(text)
	}
	return r.redactText(text)
}

func (r *Redactor) redactText(text string) string {
	p := compiled()
	// Upper case first: the (?i) rules also match ſ, whose upper case is S.
	folded := strings.ToLower(strings.ToUpper(text))
	for i := range p.text {
		rule := &p.text[i]
		if rule.words == nil || slices.ContainsFunc(rule.words, func(word string) bool { return strings.Contains(folded, word) }) {
			text = r.apply(p, rule, text)
		}
	}
	return text
}

func (r *Redactor) apply(p *patterns, rule *rule, text string) string {
	masked := maskEscapes(text)
	if rule.digits {
		masked = maskFractions(p, masked)
	}
	matches := rule.re.FindAllStringSubmatchIndex(masked, -1)
	if matches == nil {
		return text
	}
	var out strings.Builder
	last := 0
	for _, match := range matches {
		start, end := match[2*rule.group], match[2*rule.group+1]
		value := text[start:end]
		switch {
		case r.issued[value]:
			continue
		case rule.keyGroup > 0 && !secretPair(p, text[match[2*rule.keyGroup]:match[2*rule.keyGroup+1]], value):
			continue
		case rule.valid != nil && !rule.valid(value):
			continue
		}
		out.WriteString(text[last:start])
		out.WriteString(r.placeholder(rule.kind, value))
		last = end
	}
	out.WriteString(text[last:])
	return out.String()
}

// maskEscapes returns text with each escape that ends in a letter, such as \n, \t or
// \u00e9, turned to spaces of the same length. The rules match on the masked text, so a
// \b in a rule sees the escape as a break and no match starts inside one, while the
// offsets of a match stay those of text.
func maskEscapes(text string) string {
	if !strings.Contains(text, `\`) {
		return text
	}
	b := []byte(text)
	for i := 0; i+1 < len(b); i++ {
		if b[i] != '\\' {
			continue
		}
		n := 2
		switch b[i+1] {
		case 'n', 'r', 't', 'b', 'f':
		case 'u':
			n = min(6, len(b)-i)
		default:
			// \\, \" and \/ stay: the key rules for escaped JSON need them.
			i++
			continue
		}
		for j := i; j < i+n; j++ {
			b[j] = ' '
		}
		i += n - 1
	}
	return string(b)
}

// maskFractions returns text with a dot in place of each character of its numbers with a
// long fraction. The digits of a rate such as 6/11 can pass for a card number. A number
// after a + or with a second dot, such as +1.4155550132, is not a fraction.
func maskFractions(p *patterns, text string) string {
	matches := p.fraction.FindAllStringIndex(text, -1)
	if matches == nil {
		return text
	}
	b := []byte(text)
	for _, at := range matches {
		before, after := text[:at[0]], text[at[1]:]
		if strings.HasSuffix(before, "+") || strings.HasSuffix(before, ".") ||
			len(after) > 1 && after[0] == '.' && after[1] >= '0' && after[1] <= '9' {
			continue
		}
		for i := at[0]; i < at[1]; i++ {
			b[i] = '.'
		}
	}
	return string(b)
}

// frame is an open JSON object or array.
type frame struct {
	object bool
	// wantKey reports that the next string in an object is a key.
	wantKey bool
	// key is the key of the value that comes next: in an object, the last key read; in
	// an array, the key of the array, so the items of {"tokens": ["..."]} count as
	// values of tokens.
	key string
}

// redactJSON redacts each key, string and number of the valid JSON document doc and
// keeps everything else as it is. A value under a key named like password goes whole.
func (r *Redactor) redactJSON(doc string) string {
	p := compiled()
	dec := json.NewDecoder(strings.NewReader(doc))
	dec.UseNumber()
	var out strings.Builder
	var stack []frame
	last := 0
	for {
		start := int(dec.InputOffset())
		token, err := dec.Token()
		if err != nil {
			// The end of doc, which json.Valid checked.
			break
		}
		end := int(dec.InputOffset())
		literal := end - len(strings.TrimLeft(doc[start:end], " \t\r\n,:"))

		var top *frame
		if len(stack) > 0 {
			top = &stack[len(stack)-1]
		}
		key := ""
		if top != nil {
			key = top.key
		}
		replacement := ""
		switch v := token.(type) {
		case json.Delim:
			switch v {
			case '{', '[':
				child := frame{object: v == '{', wantKey: v == '{'}
				if v == '[' {
					child.key = key
				}
				stack = append(stack, child)
				continue
			default:
				stack = stack[:len(stack)-1]
			}
		case string:
			if top != nil && top.object && top.wantKey {
				top.key, top.wantKey = v, false
				if redacted := r.redactText(v); redacted != v {
					out.WriteString(doc[last:literal])
					out.WriteString(quote(redacted))
					last = end
				}
				continue
			}
			replacement = r.jsonString(p, key, v)
		case json.Number:
			replacement = r.jsonNumber(p, key, v.String())
		}
		if replacement != "" {
			out.WriteString(doc[last:literal])
			out.WriteString(replacement)
			last = end
		}
		if len(stack) > 0 && stack[len(stack)-1].object {
			stack[len(stack)-1].wantKey = true
		}
	}
	out.WriteString(doc[last:])
	return out.String()
}

// jsonString returns the literal that replaces the string value under key, or "" to
// keep it.
func (r *Redactor) jsonString(p *patterns, key, value string) string {
	if key != "" && p.secretKey.MatchString(key) && secretPair(p, key, value) && !r.issued[value] {
		return quote(r.placeholder(secret, value))
	}
	if redacted := r.redact(value); redacted != value {
		return quote(redacted)
	}
	return ""
}

// jsonNumber returns the literal that replaces the number under key, or "" to keep it.
// A number becomes a string only when it is redacted, such as a card number. One with a
// fraction or an exponent is no card or phone number.
func (r *Redactor) jsonNumber(p *patterns, key, number string) string {
	if key != "" && p.secretKey.MatchString(key) && secretPair(p, key, number) {
		return quote(r.placeholder(secret, number))
	}
	if strings.ContainsAny(number, ".eE") {
		return ""
	}
	if redacted := r.redactText(number); redacted != number {
		return quote(redacted)
	}
	return ""
}

// quote encodes s as a JSON string. It leaves <, > and & as they are, for the model to
// read.
func quote(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s) // A string always encodes.
	return strings.TrimSuffix(b.String(), "\n")
}

func (r *Redactor) placeholder(k kind, value string) string {
	if placeholder, ok := r.placeholders[value]; ok {
		return placeholder
	}
	r.counts[k]++
	placeholder := fmt.Sprintf("[%s_%d]", k, r.counts[k])
	r.placeholders[value] = placeholder
	r.issued[placeholder] = true
	return placeholder
}

// secretPair reports whether value, under a key named like a secret, is one. Any value
// is, under a strong key such as password or api_key, except a literal such as true, a type
// name, a mode of fetch credentials or the scheme of an Authorization header. Under a token key, only a value with a letter
// is, which keeps token counts such as max_tokens=4096.
func secretPair(p *patterns, key, value string) bool {
	switch strings.ToLower(value) {
	case "", "true", "false", "null", "none", "undefined", "bearer", "basic",
		"string", "str", "bytes", "int", "integer", "number", "bool", "boolean", "object", "any",
		"include", "omit", "same-origin":
		return false
	}
	return p.strongKey.MatchString(key) || strings.ContainsFunc(value, unicode.IsLetter)
}

// notGitRemote rejects the user and host of a git remote, such as
// git@github.com:acme/repo.git.
func notGitRemote(value string) bool {
	return !strings.HasPrefix(value, "git@")
}

// luhnCard reports a card number: 13 to 19 digits that pass the Luhn check, starting
// with 2 to 6 (the card networks), so no epoch timestamp passes.
func luhnCard(value string) bool {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, value)
	if len(digits) < 13 || len(digits) > 19 || digits[0] < '2' || digits[0] > '6' {
		return false
	}
	sum := 0
	for i := range len(digits) {
		d := int(digits[len(digits)-1-i] - '0')
		if i%2 == 1 {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return sum%10 == 0
}

// FindPlaceholders returns the positions of the placeholders in text, as
// regexp.FindAllStringIndex does.
func FindPlaceholders(text string) [][]int {
	return compiled().placeholder.FindAllStringIndex(text, -1)
}

type contextKey struct{}

// NewContext returns the context of a request whose answer goes to a model. An API
// handler that cuts, marks or searches text passes the full text through redact first: a
// part of a secret matches no rule.
func NewContext(ctx context.Context, redact func(string) string) context.Context {
	return context.WithValue(ctx, contextKey{}, redact)
}

// FromContext returns the redact of NewContext, or nil for a request that gets its
// answer as it is stored, such as one of the console.
func FromContext(ctx context.Context) func(string) string {
	redact, _ := ctx.Value(contextKey{}).(func(string) string)
	return redact
}
