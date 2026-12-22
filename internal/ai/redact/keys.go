package redact

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// class tells what the name of a key says about its value. A value inside an object or an
// array has the highest class of the keys above it.
type class int

const (
	// plainKey says nothing.
	plainKey class = iota
	// tokenKey is a key such as token or tokens, which also names the pieces of a text and
	// their counts: only a value that looks random is a secret.
	tokenKey
	// authTokenKey is a key such as access_token or cookie: a value with a letter is a secret,
	// and a number, such as a lifetime or a version, is not.
	authTokenKey
	// secretKey is a key such as password: each value is a secret.
	secretKey
)

// keyWords are the words of the keys that have a class. Each such key holds one of them.
var keyWords = []string{"pass", "pwd", "secret", "key", "credential", "authorization", "cookie", "token", "jwt", "sig"}

// keyNames match the names of keys in the form of normalKey.
type keyNames struct {
	secret, authToken, pageToken, token, id *regexp.Regexp
}

func compileKeyNames() keyNames {
	return keyNames{
		// secret and not secretary, db_pass and not bypass.
		secret: regexp.MustCompile(`pass_?(?:word|wd|phrase|code)|pwd|credential|authorization|secret(?:$|[^a]|a[^r])|` +
			`(?:api|access|account|private|signing|encryption|master)_?key|(?:_|db|user|smtp|admin|root)pass$`),
		authToken: regexp.MustCompile(`(?:^|_)(?:access|o?auth|refresh|id|api|session|security|csrf|xsrf|bearer|bot|client)_?tokens?(?:_|$)|(?:^|_)cookies?$|(?:^|_)(?:jwt|sig)(?:_|$)|amz_signature$`),
		// A caller needs the token of the next page.
		pageToken: regexp.MustCompile(`(?:page|next|continuation)_?token$`),
		// token and not tokenizer. pass alone is a password, or a count of tests.
		token: regexp.MustCompile(`tokens?(?:_|$)|^pass$`),
		id:    regexp.MustCompile(`(?:^|_)(?:id|uuid)s?$`),
	}
}

// normalKey returns key in lower case, with _ between its words: apiKey, API-Key and api.key
// are all api_key.
func normalKey(key string) string {
	var b strings.Builder
	var last rune
	for _, r := range key {
		switch {
		case r == '-' || r == '.' || r == ' ':
			r = '_'
		case unicode.IsUpper(r) && unicode.IsLower(last):
			b.WriteByte('_')
		}
		// Upper case first: the (?i) rules also match ſ, whose upper case is S.
		b.WriteRune(unicode.ToLower(unicode.ToUpper(r)))
		last = r
	}
	return b.String()
}

// hasAny reports whether s contains one of words.
func hasAny(s string, words []string) bool {
	return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(s, word) })
}

func (p *patterns) classOf(key string) class {
	name := normalKey(key)
	if !hasAny(name, keyWords) || p.startsRedacted(key) {
		return plainKey
	}
	switch key {
	case "PASS", "PWD", "OLDPWD": // The result of a Go test, and the directories of a shell.
		return plainKey
	}
	switch {
	case p.names.secret.MatchString(name):
		return secretKey
	case p.names.authToken.MatchString(name):
		return authTokenKey
	case p.names.pageToken.MatchString(name):
		return plainKey
	case p.names.token.MatchString(name):
		return tokenKey
	}
	return plainKey
}

// classInside returns the class of key in an object of the class parent. The words of a JSON
// Schema describe a password and do not hold one.
func (p *patterns) classInside(parent class, key string) class {
	switch key {
	case "type", "title", "description", "format", "pattern", "required", "minLength", "maxLength", "$ref":
		return plainKey
	}
	return max(parent, p.classOf(key))
}

// maxHead is how much of a value the checks read, so a long one costs no more.
const maxHead = 256

const digits = "0123456789"

// isSecret reports whether value, under a key of the class c, is a secret. A placeholder, a
// literal such as true, the name of a type, a mode of fetch credentials and the scheme of an
// Authorization header, also before its placeholder, never are.
func (p *patterns) isSecret(c class, value string) bool {
	value = strings.TrimSpace(value[:min(len(value), maxHead)])
	switch strings.ToLower(value) {
	case "", "true", "false", "null", "nil", "none", "undefined", "bearer", "basic", "token", "apikey",
		"string", "str", "bytes", "int", "integer", "number", "bool", "boolean", "object", "any",
		"include", "omit", "same-origin":
		return false
	}
	if _, rest, _ := strings.Cut(value, " "); p.startsRedacted(value) || p.startsRedacted(rest) {
		return false
	}
	switch c {
	case secretKey:
		return true
	case authTokenKey:
		return strings.ContainsFunc(value, unicode.IsLetter)
	case tokenKey:
		return len(value) >= 6 && !strings.ContainsAny(value, " \t\r\n") &&
			(strings.ContainsAny(value, digits) && strings.ContainsFunc(value, unicode.IsLetter) || longestWord(value) >= 16)
	default:
		return false
	}
}

// longestWord returns the length of the longest run of letters and digits in s.
func longestWord(s string) int {
	longest := 0
	for word := range strings.FieldsFuncSeq(s, isPunct) {
		longest = max(longest, len(word))
	}
	return longest
}

func isPunct(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }

// isCode reports whether value, which stands without quotes after key, is no value but
// punctuation, the next key, or code: getToken(), req.headers.token, ${TOKEN}, <token>.
func (p *patterns) isCode(key, value string) bool {
	value = value[:min(len(value), maxHead)]
	if strings.HasSuffix(value, ":") || !strings.ContainsFunc(value, func(r rune) bool { return !isPunct(r) }) || p.code.MatchString(value) {
		return true
	}
	name := strings.TrimRight(strings.TrimLeft(value, "$&*!`"), ")]}>:?!.|`")
	if !p.isSecret(secretKey, name) {
		return true // A type name before a bracket, as in (token: string).
	}
	if !p.path.MatchString(name) {
		return false
	}
	if dot := strings.LastIndexAny(name, ".>:"); dot >= 0 {
		return p.classOf(name[dot+1:]) != plainKey
	}
	// password: password, and the name of a variable, such as DB_PASSWORD or, for a token,
	// maxTokens: a password can be SuperSecret.
	isVariable := p.classOf(key) == tokenKey || strings.Contains(name, "_") && strings.ToUpper(name) == name
	// api_key: key takes the variable key.
	isLastWord := (name == "key" || name == "token") && strings.HasSuffix(normalKey(key), name)
	return normalKey(name) == normalKey(key) || isLastWord || isVariable && p.classOf(name) != plainKey
}

// isIDKey reports whether key names an identifier, such as order_id.
func (p *patterns) isIDKey(key string) bool { return p.names.id.MatchString(normalKey(key)) }
