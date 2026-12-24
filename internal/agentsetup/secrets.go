package agentsetup

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/continua-ai/continua/internal/ai/redact"
)

// SecretText stands in the place of a key or a password that only its place gives away.
const SecretText = "[A key or a password]"

var (
	secretName = regexp.MustCompile(`(?i)(password|passwort|passwd|passphrase|\bpwd\b|secret|token|api[ _-]?key|access[ _-]?key|private[ _-]?key|credential)`)
	// labelled is a line with a name and one word as its value, without the signs of Markdown.
	labelled = regexp.MustCompile(`^(.*?\S)\s*[:=]\s*(\S+)$`)
	// login is what comes after the name of a user in a command or in a .netrc.
	login     = regexp.MustCompile(`(?:\b(?:curl|wget|https?)\b.*\s(?:-u|--user)[ =]?['"]?[^\s:'"]+:|\blogin\s+\S+\s+password\s+)([^\s'"$<{\[][^\s'"]*)`)
	fileName  = regexp.MustCompile(`\.\w{1,5}$`)
	constant  = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	markdown  = strings.NewReplacer("**", "", "__", "", "`", "")
	tableRule = regexp.MustCompile(`^[\s|:-]+$`)
)

const (
	mostSecretLabel   = 6
	leastSecret       = 6
	leastSecretLetter = 12
)

// WithoutSecrets masks the keys and passwords of an instruction file, also those that only Markdown shows as one: in a
// table, after a bold name, or below a heading.
func WithoutSecrets(text string) string {
	return redact.NewSecrets().Redact(maskValues(text))
}

func maskValues(text string) string {
	lines := strings.SplitAfter(text, "\n")
	for i, value := range secretValues(lines) {
		lines[i] = strings.ReplaceAll(lines[i], value, SecretText)
	}
	return strings.Join(lines, "")
}

// secretValues returns what looks like a key or a password, by the number of its line.
func secretValues(lines []string) map[int]string {
	found := map[int]string{}
	var header []string
	below := false // The next line with a text is the value of the name above it.
	for i, line := range lines {
		text := strings.TrimSpace(markdown.Replace(line))
		if text == "" || fence.MatchString(line) {
			continue
		}
		if m := login.FindStringSubmatch(line); len(m) > 0 {
			found[i] = m[1]
			continue
		}
		if strings.HasPrefix(text, "|") {
			cells := strings.Split(strings.Trim(text, "|"), "|")
			if header == nil {
				header = cells
			}
			for n, cell := range cells {
				value := strings.TrimSpace(cell)
				isNamed := n > 0 && isSecretName(cells[n-1]) || n < len(header) && isSecretName(header[n])
				if isNamed && !tableRule.MatchString(text) && isSecretValue(value) {
					found[i] = value
				}
			}
			below = false
			continue
		}
		header = nil
		text = strings.TrimSpace(strings.TrimLeft(withoutSign(text), "#>"))
		if value := strings.TrimRight(text, ".,;"); below && isSecretValue(value) {
			found[i] = value
		}
		below = isSecretName(strings.TrimRight(text, ":= ")) && (strings.ContainsAny(text[len(text)-1:], ":=") || heading.MatchString(line))
		if m := labelled.FindStringSubmatch(text); len(m) > 0 && isSecretName(m[1]) {
			if value := strings.TrimRight(m[2], ".,;"); isSecretValue(value) {
				found[i] = value
			}
		}
	}
	return found
}

func isSecretName(label string) bool {
	return secretName.MatchString(label) && len(strings.Fields(label)) <= mostSecretLabel
}

// isSecretValue is false for a word that says where the secret is, such as a file or a variable.
func isSecretValue(value string) bool {
	if len(value) < leastSecret || strings.ContainsAny(value, " \t()<>{}[]$") || strings.ContainsAny(value[:1], "/.~@") ||
		fileName.MatchString(value) || constant.MatchString(value) || strings.Contains(value, "://") {
		return false
	}
	letters := 0
	for _, r := range value {
		if unicode.IsLetter(r) {
			letters++
		}
	}
	return letters >= leastSecretLetter || letters > 0 && strings.ContainsAny(value, "0123456789")
}
