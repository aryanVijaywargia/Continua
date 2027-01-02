package shim

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/aryanvijaywargia/continua/internal/ai/redact"
)

// Hidden is what continua shows in place of a part of a command that can be a secret: of an
// upstream, or of the launch of `continua run`.
const Hidden = "[HIDDEN]"

var (
	// assignment is NAME=VALUE or --flag=VALUE.
	assignment = regexp.MustCompile(`^([-/]*[A-Za-z_][A-Za-z0-9_.\-]*)=((?s:.*))$`)
	// envFlag is a docker flag with an environment variable in it, as in -eNAME.
	envFlag = regexp.MustCompile(`^-[a-z][A-Z][A-Z0-9_]*$`)
	// flagName is a flag without a value in it. Windows programs have flags such as /token.
	flagName = regexp.MustCompile(`^(?:-|--|/)[A-Za-z][A-Za-z0-9_.\-]*$`)
	address  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.\-]*://`)
	ipv4     = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	// nameWord finds the words of a name in any notation: api-key, apiKey, API_KEY.
	nameWord = regexp.MustCompile(`[A-Z]?[a-z]+|[A-Z]+`)
)

// secretWords are the words, and secretParts the texts, that make a name the name of a
// secret. Many programs take user:password with -u, and some a password with -p or -a.
var (
	secretWords = map[string]bool{
		"key": true, "keys": true, "pat": true, "pass": true, "pwd": true, "auth": true, "oauth": true, "authorization": true,
		"cred": true, "creds": true, "user": true, "username": true, "login": true, "header": true, "headers": true, "bearer": true,
		"cookie": true, "cookies": true, "session": true, "sig": true, "signature": true, "jwt": true, "pin": true, "otp": true,
		"dsn": true, "connection": true, "license": true, "licence": true, "private": true, "u": true, "p": true, "a": true, "h": true,
	}
	secretParts = []string{"password", "passwd", "passphrase", "secret", "token", "apikey", "credential"}
)

// plainWord is a text that a shell takes as it is.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=][A-Za-z0-9_./:@%+=-]*$|^-[A-Za-z0-9_./:@%+=-]+$`)

// ShellWord returns text as one word of a command line for people to copy.
func ShellWord(text string) string {
	if plainWord.MatchString(text) {
		return text
	}
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}

// shownArgs returns the command of an upstream for people to read. It shows the program,
// the names of the flags, and plain words: names, paths, versions and small numbers. It
// hides everything else, and each value whose name says that it is a secret, also when it
// is none. A secret that looks like a plain word and has no such name stays.
func shownArgs(argv []string) []string {
	shown := make([]string, len(argv))
	for i, arg := range argv {
		switch {
		case i == 0:
			shown[i] = arg
		case namesSecret(argv[i-1]) && !strings.HasPrefix(arg, "--"):
			shown[i] = Hidden
		default:
			shown[i] = shownArg(arg)
		}
	}
	return shown
}

func shownArg(arg string) string {
	if m := assignment.FindStringSubmatch(arg); m != nil {
		name, value := m[1], m[2]
		isVariable := !strings.HasPrefix(name, "-") && !strings.HasPrefix(name, "/") || envFlag.MatchString(name)
		switch {
		case !plain(name):
			return Hidden
		case isVariable || secretName(name):
			return name + "=" + Hidden
		}
		return name + "=" + shownValue(value)
	}
	if hasValue(arg) {
		return arg[:2] + Hidden
	}
	return shownValue(arg)
}

// hasValue reports whether a short flag has its value behind it, as in -pPASSW0RD.
func hasValue(arg string) bool {
	return len(arg) > 2 && arg[0] == '-' && arg[1] != '-' && strings.ContainsFunc(arg, unicode.IsDigit)
}

func shownValue(value string) string {
	switch {
	case address.MatchString(value):
		return shownURL(value)
	case plain(value):
		return value
	}
	return Hidden
}

// shownURL hides the user, the query and the fragment of a URL, and a host or a path that
// is not plain.
func shownURL(text string) string {
	u, err := url.Parse(text)
	if err != nil {
		return Hidden
	}
	shown := u.Scheme + "://"
	if u.User != nil {
		shown += Hidden + "@"
	}
	if !plain(u.Host) {
		return shown + Hidden
	}
	shown += u.Host
	if path := u.EscapedPath(); plain(path) {
		shown += path
	} else {
		shown += "/" + Hidden
	}
	if u.RawQuery != "" || u.Fragment != "" {
		shown += "?" + Hidden
	}
	return shown
}

// namesSecret reports whether the argument after this one is the value of a secret.
func namesSecret(arg string) bool {
	arg = strings.TrimSpace(arg)
	return flagName.MatchString(arg) && !hasValue(arg) && secretName(arg)
}

func secretName(name string) bool {
	lower := strings.ToLower(name)
	for _, part := range secretParts {
		if strings.Contains(strings.NewReplacer("-", "", "_", "", ".", "").Replace(lower), part) {
			return true
		}
	}
	for _, word := range nameWord.FindAllString(name, -1) {
		if secretWords[strings.ToLower(word)] {
			return true
		}
	}
	return false
}

// plain reports whether text is made of words and small numbers, with the signs of paths,
// packages and versions between them. The random text of a token is not, and neither is
// user:password@host, nor what the redaction for the AI features finds, such as an email
// address.
func plain(text string) bool {
	if _, after, found := strings.Cut(text, ":"); found && strings.Contains(after, "@") {
		return false
	}
	digits := 0
	word := func(part string) bool {
		letters := strings.TrimRightFunc(part, unicode.IsDigit)
		tail := len(part) - len(letters)
		switch {
		case letters == "":
			return tail <= 6
		case !strings.ContainsFunc(letters, unicode.IsDigit):
			return len(letters) <= 24 && tail <= 3 // server, python3
		default:
			return len(part) <= 4 // 30s, 4o
		}
	}
	for _, r := range ipv4.ReplaceAllString(text, "") {
		if unicode.IsDigit(r) {
			digits++
		}
	}
	if digits > 8 {
		return false
	}
	for part := range strings.FieldsFuncSeq(text, func(r rune) bool { return strings.ContainsRune(`-_./\:@,+~`, r) }) {
		if strings.ContainsFunc(part, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) || !word(part) {
			return false
		}
	}
	return redact.New().Redact(text) == text
}
