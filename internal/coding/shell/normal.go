package shell

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

// maxNormal is the length of a normalized line.
const maxNormal = 200

var (
	numberWord = regexp.MustCompile(`\d+`)
	uuidWord   = regexp.MustCompile(`\b[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}\b`)
	hashWord   = regexp.MustCompile(`\b[0-9a-f]*(?:\d[0-9a-f]*[a-f]|[a-f][0-9a-f]*\d)[0-9a-f]*\b`)
	fileWord   = regexp.MustCompile(`^[\w.@-]+\.[A-Za-z]\w{0,4}$`)
)

// lineRange is what sed prints, in a Normalized line.
var lineRange = regexp.MustCompile(`^N(,N)?p$`)

// cutLine is the end that shorten gives a line.
var cutLine = regexp.MustCompile(` …[0-9a-f]{12}$`)

// minHash is the length of a short commit hash.
const minHash = 7

// Normalized is the line with all paths, numbers, hashes and free texts made equal, and
// without what prepares the shell or shortens the output. Two lines that do the same work
// have the same one. It is empty for a line that only prepares.
func (l *Line) Normalized() string {
	var text strings.Builder
	last := 0
	for i := range l.Commands {
		command := &l.Commands[i]
		if command.prepares() || command.shortens() {
			continue
		}
		if text.Len() > 0 {
			if command.readsPipe && command.pipeline == last {
				text.WriteString(" | ")
			} else {
				text.WriteString("; ")
			}
		}
		last = command.pipeline
		text.WriteString(command.normalized())
	}
	return shorten(text.String())
}

// Parts are the commands of a Normalized line, each in full.
func (l *Line) Parts() []string {
	var parts []string
	for i := range l.Commands {
		if command := &l.Commands[i]; !command.prepares() && !command.shortens() {
			parts = append(parts, command.normalized())
		}
	}
	return parts
}

// IsCut reports whether a Normalized line was too long, so that its last commands are not in it.
func IsCut(normalized string) bool { return cutLine.MatchString(normalized) }

func (c *Command) normalized() string {
	words := []string{c.Program}
	// The name of a script or a target says what the command does, so it stays.
	kept := strings.Fields(c.Subcommand)
	for _, arg := range c.Args {
		if len(kept) > 0 && (arg == kept[0] || strings.HasSuffix(arg, "/"+kept[0])) {
			words = append(words, kept[0])
			kept = kept[1:]
			continue
		}
		words = append(words, normalWord(arg))
	}
	return strings.Join(words, " ")
}

func normalWord(word string) string {
	if strings.HasPrefix(word, "-") {
		if name, value, found := strings.Cut(word, "="); found {
			return name + "=" + normalWord(value)
		}
		return numberWord.ReplaceAllString(word, "N")
	}
	switch {
	case strings.ContainsAny(word, " \t\n"):
		return "TEXT"
	case strings.Contains(word, "/") && !strings.HasPrefix(word, "@"), fileWord.MatchString(word):
		return "PATH"
	}
	word = uuidWord.ReplaceAllString(word, "HASH")
	word = hashWord.ReplaceAllStringFunc(word, func(found string) string {
		if len(found) < minHash {
			return found
		}
		return "HASH"
	})
	return numberWord.ReplaceAllString(word, "N")
}

// shorten cuts a long text, with a hash of the whole at its end, so that two long texts stay
// different.
func shorten(text string) string {
	if len(text) <= maxNormal {
		return text
	}
	sum := sha256.Sum256([]byte(text))
	end := " …" + hex.EncodeToString(sum[:6])
	return strings.ToValidUTF8(text[:maxNormal-len(end)], "") + end
}

// Readable is a Normalized line for a person: `cat PATH` becomes `cat <path>`.
func Readable(normalized string) string {
	words := strings.Split(normalized, " ")
	for i, word := range words {
		// A semicolon comes right after the last word of a command.
		word, isLast := strings.CutSuffix(word, ";")
		if lineRange.MatchString(word) {
			word = "LINES"
		}
		name, value, found := strings.Cut(word, "=")
		if !found {
			name, value = "", word
		} else {
			name += "="
		}
		switch value {
		case "PATH", "TEXT", "HASH", "LINES", "N":
			words[i] = name + "<" + placeholders[value] + ">"
			if isLast {
				words[i] += ";"
			}
		}
	}
	return strings.Join(words, " ")
}

var placeholders = map[string]string{"PATH": "path", "TEXT": "text", "HASH": "id", "LINES": "lines", "N": "number"}
