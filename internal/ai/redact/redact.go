// Package redact replaces secrets and personal data in text before the text goes to a
// model. It backs the "Redact secrets and PII" setting, which is on by default.
//
// Secrets: API keys (sk-, sk-ant-, AKIA and ASIA, ghp_ and the other GitHub token
// prefixes, AIza, xox), JWTs, PEM blocks, bearer and basic credentials, URL passwords,
// and the values of JSON keys and key=value pairs named like password, secret, token or
// api_key. Personal data: email addresses, phone numbers, and card numbers that pass
// the Luhn check.
//
// Each value becomes a placeholder such as [SECRET_3] or [EMAIL_1], the same one each
// time the value comes back, so the model can still tell two values apart. No pattern
// matches a quote or a backslash outside an escape, so redacted JSON stays valid JSON.
package redact

import (
	"fmt"
	"regexp"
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

// secretName matches a key that names a secret.
const secretName = `[a-z0-9_.\-]*(?:password|passwd|secret|token|api[_\-]?key|access[_\-]?key|private[_\-]?key|credential|authorization)[a-z0-9_.\-]*`

// rule is one pattern. group is the submatch that holds the value to replace: 0 for the
// whole match. valid, when set, keeps a match that it rejects.
type rule struct {
	kind  kind
	re    *regexp.Regexp
	group int
	valid func(string) bool
}

// rules run in order, each on the output of the one before. The JSON key rules come
// first, so a value they replace whole keeps one placeholder when a later rule, such as
// the JWT rule, finds the same value elsewhere. They compile on first use, so a server
// that never redacts never compiles them.
var rules = sync.OnceValue(func() []rule {
	return []rule{
		// "password": "...", and the same inside a JSON string, where the quotes are \".
		{kind: secret, re: regexp.MustCompile(`(?i)"` + secretName + `"\s*:\s*"((?:[^"\\]|\\.)*)"`), group: 1, valid: notEmpty},
		{kind: secret, re: regexp.MustCompile(`(?i)\\"` + secretName + `\\"\s*:\s*\\"((?:[^"\\]|\\[^"])*)\\"`), group: 1, valid: notEmpty},
		{kind: secret, re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----(?:[^"\\]|\\[^"])*?-----END [A-Z0-9 ]+-----`)},
		{kind: secret, re: regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`)},
		{kind: secret, re: regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.\-]*://[^\s/:@"\\]+:([^\s/@"\\]+)@`), group: 1},
		{kind: secret, re: regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9\-._~+/]{16,}=*)`), group: 1},
		{kind: secret, re: regexp.MustCompile(`(?i)\bauthorization["']?\s*[:=]\s*["']?basic\s+([A-Za-z0-9+/]{8,}={0,2})`), group: 1},
		// password=..., api_key: ... in env lines, logs and query strings.
		{kind: secret, re: regexp.MustCompile(`(?i)\b` + secretName + `\s*=\s*([^\s&"'\\,;]+)`), group: 1, valid: plausibleSecret},
		{kind: secret, re: regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_\-]{16,}|(?:AKIA|ASIA)[0-9A-Z]{16}\b|gh[pousr]_[A-Za-z0-9]{30,}|` +
			`github_pat_[A-Za-z0-9_]{30,}|AIza[0-9A-Za-z_\-]{35}|xox[abprs]-[A-Za-z0-9\-]{10,})`)},
		{kind: email, re: regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,}\b`)},
		{kind: card, re: regexp.MustCompile(`\b(?:\d[ \-]?){12,18}\d\b`), valid: luhnCard},
		{kind: phone, re: regexp.MustCompile(`(?:\+\d{1,3}[\s.\-]?)?(?:\(\d{3}\)|\b\d{3})[\s.\-]\d{3}[\s.\-]\d{4}\b|` +
			`\+[1-9](?:[\s.\-]?\d){7,14}\b`)},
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
	all := rules()
	for i := range all {
		text = r.apply(&all[i], text)
	}
	return text
}

func (r *Redactor) apply(rule *rule, text string) string {
	matches := rule.re.FindAllStringSubmatchIndex(text, -1)
	if matches == nil {
		return text
	}
	var out strings.Builder
	last := 0
	for _, match := range matches {
		start, end := match[2*rule.group], match[2*rule.group+1]
		value := text[start:end]
		if r.issued[value] || (rule.valid != nil && !rule.valid(value)) {
			continue
		}
		out.WriteString(text[last:start])
		out.WriteString(r.placeholder(rule.kind, value))
		last = end
	}
	out.WriteString(text[last:])
	return out.String()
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

func notEmpty(value string) bool { return value != "" }

// plausibleSecret rejects the values of a key=value pair that hold no secret, such as
// max_tokens=4096 or use_token=true.
func plausibleSecret(value string) bool {
	switch strings.ToLower(value) {
	case "true", "false", "null", "none", "undefined":
		return false
	}
	return strings.ContainsFunc(value, unicode.IsLetter)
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
