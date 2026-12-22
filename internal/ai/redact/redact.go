// Package redact replaces secrets and personal data in text before the text goes to a
// model. It backs the "Redact secrets and PII" setting, which is on by default.
//
// Secrets: API keys (sk-, sk-ant-, Stripe sk_live_ and sk_test_, AKIA and ASIA, ghp_ and
// the other GitHub token prefixes, AIza, xox, and the keys of GitLab, npm, Hugging Face,
// SendGrid, DigitalOcean, Shopify and Google OAuth), Slack webhooks, JWTs, PEM blocks, bearer and basic
// credentials, cookies, URL passwords, and the values of keys named like password, secret,
// token or api_key: in JSON, in Python dicts, in key=value and key: value pairs, also when they
// are URL-encoded, in YAML blocks, after a flag, and as the name and the value of a header.
// Personal data: email addresses, phone numbers, and card numbers that pass the Luhn check.
//
// The name of a key decides how much its value must look like a secret (class), and a value
// that is code, such as getToken(), stays. A name that says identifier, such as order_id,
// keeps digits that could be a card number.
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
// Redaction is best effort: a secret in free text that no pattern knows goes through, and so
// does one in Base64 without a key that names it.
package redact

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// Version counts the changes of the rules that find more secrets. Raise it with such a
// change: the search index of payload text holds redacted text, and is made again then.
const Version = 2

// kind names what a placeholder stands for.
type kind string

const (
	secret kind = "SECRET"
	email  kind = "EMAIL"
	phone  kind = "PHONE"
	card   kind = "CARD"
)

// rule is one pattern. group is the submatch that holds the value to replace: 0 for the
// whole match. valid, when set, keeps a match that it rejects; before is the text before the
// value. digits marks a rule for numbers, which does not look into a decimal fraction. words
// are in lower case, and each match holds one of them: a text without them skips the rule,
// which takes most of the time of a text with no secrets.
type rule struct {
	words  []string
	kind   kind
	re     *regexp.Regexp
	group  int
	valid  func(p *patterns, before, value string) bool
	digits bool
}

type patterns struct {
	// first are the rules that run before the pairs: they know more of a value than its key
	// and its first word. rest are the rules after them. Each rule runs on the output of the
	// one before, so a value that a pair replaces whole keeps one placeholder when a later
	// rule, such as the JWT rule, finds the same value elsewhere.
	first, rest []rule
	names       keyNames
	forms       forms
	// pair matches a key that can have a class and the sign after it.
	pair *regexp.Regexp
	// code and path match values without quotes that are code: the start of a call or of a
	// composite, a variable of a shell or a template, a keyword; and a name with its parts.
	code, path *regexp.Regexp
	// placeholder matches what a Redactor writes in place of a value.
	placeholder *regexp.Regexp
	// fraction matches a number with a long fraction, such as 0.5454545454545454.
	fraction *regexp.Regexp
	// network matches the digits of a card number of a card network.
	network *regexp.Regexp
}

// compiled holds the patterns. They compile on first use, so a server that never
// redacts never compiles them.
var compiled = sync.OnceValue(func() *patterns {
	const name = `[A-Za-z_]\w*`
	// arguments matches a character of a command, also over a line that ends in a backslash. It
	// stops at the next command.
	const arguments = `(?:[^\n\f|;&]|&[^\n\f&]|\\[\n\f])`
	return &patterns{
		names: compileKeyNames(),
		forms: compileForms(),
		pair:  regexp.MustCompile(`(?i)([a-z0-9_.\-]*(?:` + strings.Join(keyWords, "|") + `)[a-z0-9_.\-]*)(?:\\*["']\]?|%22)?\s*(:=|=>|=+|:+|%3[ad])\s*(?:%22)?`),
		code: regexp.MustCompile(`^(?:[&*!]*(?:[A-Za-z_]+|` + name + `(?:(?:\.|->|::|\?\.)` + name + `)+)!?[(\[{<]|` + name + `\(.*\)$|` +
			`\([^)]*$|\[\]|\$[({]|\$[A-Z_][A-Z0-9_]*$|\{\{|%[a-z]\W*$|<[A-Za-z]|(?:await|new|function|async|lambda|range)$)`),
		path:        regexp.MustCompile(`^` + name + `(?:(?:\.|->|::|\?\.)` + name + `)*$`),
		placeholder: regexp.MustCompile(fmt.Sprintf(`\[(?:%s|%s|%s|%s)_\d+\]`, secret, email, phone, card)),
		// A card number with spaces or dashes has at most 6 digits in a row.
		fraction: regexp.MustCompile(`\b\d+\.\d{7,}(?:[eE][+\-]?\d+)?\b`),
		// Visa, Mastercard and Maestro, American Express, Diners Club, JCB, and Discover and UnionPay.
		network: regexp.MustCompile(`^(?:4(?:\d{12}|\d{15}|\d{18})|(?:5\d|2[2-7]|35)\d{14}|3[47]\d{13}|3[0689]\d{12}|6\d{15,18})$`),
		first: []rule{
			{kind: secret, words: []string{"cookie"}, re: regexp.MustCompile(`(?i)cookie\\*["']?\s*[:=]\s*\\*["']?([^\s=;,"'\\]+=[^\r\n\f"'\\]*)`), group: 1},
			// Any scheme, such as Bearer, Bot or AWS4-HMAC-SHA256, before the characters of a
			// token, so <token> and ${TOKEN} stay. The first part of Digest is a name such as
			// username=, and its secret is the hex of response=.
			{kind: secret, words: []string{"authorization"}, re: regexp.MustCompile(
				`(?i)authorization\\*["']?\s*[:=]\s*\\*["']?[a-z][\w-]*\s+([a-z0-9\-._~+/=:%]{8,})`), group: 1,
				valid: func(_ *patterns, _, value string) bool {
					return !strings.HasSuffix(value, "=") || strings.Count(value, "=") > 1
				}},
			{kind: secret, words: []string{"signature=", "response="}, re: regexp.MustCompile(`(?i)\b(?:signature|response)=\\*"?([0-9a-f]{32,})\b`), group: 1},
		},
		rest: []rule{
			// No body holds --, so a BEGIN without an END stops at the next BEGIN.
			{kind: secret, words: []string{"-----begin"}, re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----(?:[^"\\\-]|-[^"\\\-]|\\[^"])*-{5,}END [A-Z0-9 ]+-----`)},
			// A block that is cut short ends where its Base64 does.
			{kind: secret, words: []string{"-----begin"}, re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----(?:[A-Za-z0-9+/=\s:,]|-[A-Za-z0-9]|\\[nrt\\])*`),
				valid: func(_ *patterns, _, value string) bool { return longestWord(value) >= 16 }},
			{kind: secret, words: []string{"eyj"}, re: regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}(?:\.[A-Za-z0-9_\-]+)?`)},
			// [truncated] is where ingest cut the text.
			{kind: secret, words: []string{"://"}, re: regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.\-]*://[^\s/:@"\\]+:([^\s/@"\\]+?)(?:@|\.\.\.\[truncated\])`), group: 1},
			{kind: secret, words: []string{"bearer"}, re: regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9\-._~+/]{16,}=*)`), group: 1},
			// The user and password of curl, and the password of mysql, which has no space before it.
			{kind: secret, words: []string{"curl"}, re: regexp.MustCompile(`\bcurl\b` + arguments + `*?\s(?:-u|--user|--proxy-user)[ =]?\\*["']?[^\s:"'\\]+:([^\s"'\\]+)`), group: 1, valid: notCode},
			{kind: secret, words: []string{"mysql", "mariadb"}, re: regexp.MustCompile(`\b(?:mysql|mariadb)[a-z\-]*\s(?:` + arguments + `*?\s)??-p\\*["']?([^\s"'\\]+)`), group: 1,
				valid: func(p *patterns, before, value string) bool {
					isPort := strings.Trim(value, digits+":") == "" && (len(value) <= 5 || strings.Contains(value, ":"))
					return !isPort && notCode(p, before, value) // docker run -p3306:3306
				}},
			{kind: secret, words: []string{"sk-"}, re: regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{16,}`), valid: notWords},
			{kind: secret, words: []string{"sk_", "rk_", "akia", "asia", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "aiza", "xox",
				"glpat-", "npm_", "hf_", "whsec_", "sg.", "dop_v1_", "shpat_", "shpca_", "shppa_", "shpss_", "ya29.", "hooks.slack.com/"},
				re: regexp.MustCompile(`\b(?:[sr]k_(?:live|test)_[0-9A-Za-z]{16,}|(?:AKIA|ASIA)[0-9A-Z]{16}\b|` +
					`gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{30,}|AIza[0-9A-Za-z_\-]{35}|` +
					`xox[abprs]-[A-Za-z0-9\-]{10,}|glpat-[A-Za-z0-9_\-]{20,}|npm_[A-Za-z0-9]{36}|hf_[A-Za-z0-9]{30,}|whsec_[A-Za-z0-9+/=]{24,}|` +
					`SG\.[A-Za-z0-9_\-]{16,}\.[A-Za-z0-9_\-]{16,}|dop_v1_[a-f0-9]{64}|shp(?:at|ca|pa|ss)_[a-fA-F0-9]{32}|ya29\.[A-Za-z0-9_\-]{20,}|` +
					`hooks\.slack\.com/services/[A-Za-z0-9/]{20,})`)},
			// A GitHub token that ingest cut short.
			{kind: secret, words: []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_"}, re: regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{16,})\.{3}\[truncated\]`), group: 1},
			{kind: email, words: []string{"@"}, re: regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9\-]+(?:\.[A-Za-z0-9\-]+)*\.[A-Za-z]{2,}\b`), valid: mailbox},
			{kind: card, digits: true, re: regexp.MustCompile(`\b(?:\d{13,19}|\d{4}(?:[ \-]\d{4}){3}|\d{4}[ \-]\d{6}[ \-]\d{4,5})\b`), valid: cardNumber},
			// With a country code or an area code in brackets; as 415-555-0132; and with spaces
			// only where each part can be one of a phone number, as three counts can look the same.
			{kind: phone, digits: true, re: regexp.MustCompile(`\+\d{1,3}[ .\-]?\(?\d{3}\)?[ .\-]\d{3}[ .\-]\d{4}\b|\(\d{3}\)[ .\-]?\d{3}[ .\-]\d{4}\b|` +
				`\b[2-9]\d{2}[ .\-](?:\d{3}[.\-]|[2-9]\d{2} )\d{4}\b|\+[1-9](?:[ .\-]?\d){7,14}\b`), valid: notInSum},
		},
	}
})

// Redactor replaces secrets and personal data with placeholders that stay stable for
// its life: use one per run. It is safe for concurrent use.
type Redactor struct {
	mu sync.Mutex
	// placeholders maps each replaced value to its placeholder.
	placeholders map[string]string
	counts       map[kind]int
}

// New returns a Redactor whose placeholders count from 1.
func New() *Redactor {
	return &Redactor{placeholders: map[string]string{}, counts: map[kind]int{}}
}

// Redact returns text with each secret and each piece of personal data replaced. A text that
// is one number has no quotes to put around a placeholder, so a caller with a JSON value of
// any type wraps it in an array.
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
	apply := func(rules []rule) {
		for i := range rules {
			if rules[i].words == nil || hasAny(folded, rules[i].words) {
				text = r.apply(p, &rules[i], text)
			}
		}
	}
	apply(p.first)
	if hasAny(folded, keyWords) {
		text = r.replace(text, secret, findPairs(p, maskEscapes(text)))
	}
	apply(p.rest)
	if hasAny(folded, keyWords) {
		// Last: a form knows only where a value starts. Before the other rules it would cut off
		// the start of a key, of a URL or of KEY="...", which they need to find the rest.
		text = r.replace(text, secret, p.forms.find(p, maskEscapes(text)))
	}
	return text
}

func (r *Redactor) apply(p *patterns, rule *rule, text string) string {
	masked := maskEscapes(text)
	if rule.digits {
		masked = maskFractions(p, masked)
	}
	var found [][2]int
	for _, match := range rule.re.FindAllStringSubmatchIndex(masked, -1) {
		start, end := match[2*rule.group], match[2*rule.group+1]
		if !p.startsRedacted(text[start:end]) && (rule.valid == nil || rule.valid(p, masked[:start], text[start:end])) {
			found = append(found, [2]int{start, end})
		}
	}
	return r.replace(text, rule.kind, found)
}

// startsRedacted reports whether value starts with a placeholder, also in backticks. A text can pass through a
// Redactor twice, and no rule replaces a placeholder.
func (p *patterns) startsRedacted(value string) bool {
	at := p.placeholder.FindStringIndex(strings.TrimLeft(value[:min(len(value), maxHead)], "`("))
	return len(at) > 0 && at[0] == 0
}

// replace puts a placeholder in place of each of the values of text at found.
func (r *Redactor) replace(text string, k kind, found [][2]int) string {
	if found == nil {
		return text
	}
	var out strings.Builder
	last := 0
	for _, at := range found {
		out.WriteString(text[last:at[0]])
		out.WriteString(r.placeholder(k, text[at[0]:at[1]]))
		last = at[1]
	}
	out.WriteString(text[last:])
	return out.String()
}

// maskEscapes returns text with each escape that ends in a letter, such as \n, \t or
// \u00e9, turned to white space of the same length: form feeds for \n and \r, which end a
// line, and spaces for the others. The rules match on the masked text, so a \b in a rule
// sees the escape as a break and no match starts inside one, while the offsets of a match
// stay those of text.
func maskEscapes(text string) string {
	if !strings.Contains(text, `\`) {
		return text
	}
	b := []byte(text)
	for i := 0; i+1 < len(b); i++ {
		if b[i] != '\\' {
			continue
		}
		n, space := 2, byte(' ')
		switch b[i+1] {
		case 'n', 'r':
			space = '\f'
		case 't', 'b', 'f':
		case 'u':
			n = min(6, len(b)-i)
		default:
			// \\, \" and \/ stay: the key rules for escaped JSON need them.
			i++
			continue
		}
		for j := i; j < i+n; j++ {
			b[j] = space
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
	// class is the class of the object or the array itself.
	class class
	// key is the key of the value that comes next, and next is the class of that value. An
	// array has both from its own key, so the items of {"tokens": ["..."]} count as values of
	// tokens.
	key  string
	next class
	// named is the class of the name in an object such as {"name": "X-Api-Key", "value": "..."}.
	named class
	// items counts the values of an array, and last is the one before, when it is a string.
	items int
	last  string
}

// redactJSON redacts each key, string and number of the valid JSON document doc and
// keeps everything else as it is. A value under a key named like password goes whole, also
// when it is in an object or an array there.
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
		var at frame
		if top != nil {
			at = *top
		}
		replacement := ""
		switch v := token.(type) {
		case json.Delim:
			switch v {
			case '{', '[':
				stack = append(stack, frame{object: v == '{', wantKey: v == '{', class: at.next, key: at.key, next: at.next})
				continue
			default:
				stack = stack[:len(stack)-1]
			}
		case string:
			if at.object && at.wantKey {
				top.key, top.next, top.wantKey = v, p.classInside(at.class, v), false
				if p.forms.valueOf.MatchString(v) {
					top.next = max(top.next, at.named)
				}
				if redacted := r.redactText(v); redacted != v {
					out.WriteString(doc[last:literal])
					out.WriteString(quote(redacted))
					last = end
				}
				continue
			}
			replacement = r.jsonString(p, &at, v, doc[end:])
			if at.object && p.forms.nameOf.MatchString(at.key) {
				top.named = p.classOfName(v)
			}
		case json.Number:
			replacement = r.jsonNumber(p, &at, v.String())
		}
		if replacement != "" {
			out.WriteString(doc[last:literal])
			out.WriteString(replacement)
			last = end
		}
		if len(stack) > 0 {
			parent := &stack[len(stack)-1]
			parent.wantKey = parent.object
			parent.items++
			parent.last, _ = token.(string)
		}
	}
	out.WriteString(doc[last:])
	return out.String()
}

// jsonString returns the literal that replaces the string value at the place at, or "" to
// keep it. rest is the document after the value.
func (r *Redactor) jsonString(p *patterns, at *frame, value, rest string) string {
	isArgument := !at.object && p.forms.flagAlone.MatchString(at.last) && p.isFlagSecret(at.last, value)
	isPair := !at.object && at.items == 1 && !slices.Contains(listKeys, at.key) && p.isPairSecret(at.last, value) &&
		strings.HasPrefix(strings.TrimLeft(rest, " \t\r\n"), "]")
	if p.isSecret(at.next, value) || isArgument || isPair {
		return quote(r.placeholder(secret, value))
	}
	if allDigits(value) && p.isIDKey(at.key) {
		return ""
	}
	if redacted := r.redact(value); redacted != value {
		return quote(redacted)
	}
	return ""
}

// jsonNumber returns the literal that replaces the number at the place at, or "" to keep it.
// A number becomes a string only when it is redacted, such as a card number. One with a
// fraction or an exponent is no card or phone number.
func (r *Redactor) jsonNumber(p *patterns, at *frame, number string) string {
	if p.isSecret(at.next, number) {
		return quote(r.placeholder(secret, number))
	}
	if strings.ContainsAny(number, ".eE") || p.isIDKey(at.key) {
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
	return placeholder
}

// notCode rejects a variable, such as $DB_PASSWORD.
func notCode(p *patterns, _, value string) bool { return !p.isCode("password", value) }

// notWords rejects a name of words, such as sk-learn-is-a-python-library.
func notWords(_ *patterns, _, value string) bool {
	return strings.ContainsAny(value, digits) || longestWord(value) >= 16
}

// version matches the domain of a package with its version, as in react@18.2.0.tgz, and the
// size of an image, as in logo@2x.png.
var version = regexp.MustCompile(`@\d+(?:\.\d+\.|x\.)`)

// mailbox rejects the versions, and the user and host of a git remote, such as
// git@github.com:acme/repo.git.
func mailbox(_ *patterns, _, value string) bool {
	return !strings.HasPrefix(value, "git@") && !version.MatchString(value)
}

// cardNumber reports the digits of a card: the length and the start are those of a card
// network, and they pass the Luhn check. Digits under a key such as order_id, and digits that
// a dash joins to a hex id, as in a traceparent header, are an identifier.
func cardNumber(p *patterns, before, value string) bool {
	number := strings.NewReplacer(" ", "", "-", "").Replace(value)
	if !p.network.MatchString(number) || hexBefore(before) || number == value && p.isIDKey(lastKey(before)) {
		return false
	}
	sum := 0
	for i := range len(number) {
		d := int(number[len(number)-1-i] - '0')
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

// hexBefore reports whether before ends in 8 hex digits and a dash.
func hexBefore(before string) bool {
	rest, ok := strings.CutSuffix(before, "-")
	return ok && len(rest) >= 8 && strings.Trim(rest[len(rest)-8:], digits+"abcdef") == ""
}

// lastKey returns the key that before ends with, in text such as order_id=, or "".
func lastKey(before string) string {
	before = before[max(0, len(before)-maxHead):]
	rest := strings.TrimRight(before, ` \"'`)
	key := strings.TrimRight(rest, ":=")
	if key == rest {
		return ""
	}
	key = strings.TrimRight(key, ` \"'`)
	return key[strings.LastIndexFunc(key, func(r rune) bool { return isPunct(r) && r != '_' && r != '-' && r != '.' })+1:]
}

// notInSum rejects a + between two values, as in x+10000000.
func notInSum(_ *patterns, before, value string) bool {
	last, _ := utf8.DecodeLastRuneInString(before)
	return value[0] != '+' || before == "" || isPunct(last)
}

// allDigits reports whether s has digits only.
func allDigits(s string) bool { return strings.Trim(s, digits) == "" }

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
