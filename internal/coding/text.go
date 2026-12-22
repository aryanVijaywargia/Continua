package coding

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/ai/redact"
)

const (
	// proseLimit is the most bytes that are stored of a prompt or an answer, and dataLimit
	// of the arguments or the result of a tool call.
	proseLimit = 64 << 10
	dataLimit  = 16 << 10
	// titleLimit is the most characters of a title.
	titleLimit = 200
	// cutMargin is more than the length of a secret. A long text is cut before it is
	// masked, and a part of a secret matches no pattern, so this much text next to that
	// first cut is masked too and then dropped.
	cutMargin = 8 << 10
)

// cleanText is a text as it is stored.
type cleanText struct {
	text          string
	originalBytes int64
	cut           bool
	// masked is how many different secrets were replaced.
	masked int
}

// clean masks the secrets of a text and cuts it.
func clean(role agentlog.Role, text string) cleanText {
	text = strings.ToValidUTF8(text, "\uFFFD")
	switch role {
	case agentlog.Title, agentlog.StepTitle:
		if role == agentlog.Title {
			text = insideTags(text)
		}
		// The first line with something in it; the rest is no part of a title.
		line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
		c := maskAndCut(line, dataLimit)
		c.text = shorten(strings.Join(strings.Fields(c.text), " "), titleLimit)
		return c
	case agentlog.Prompt:
		return maskAndCut(text, proseLimit)
	default:
		return maskAndCut(text, dataLimit)
	}
}

// maskName returns the name of a skill or an MCP server. Those come from the files of the user
// or from a command, so a name can be a secret.
func maskName(name string) string {
	if name == "" {
		return ""
	}
	return redact.NewSecrets().Redact(name)
}

// plainName is the form of the names that an agent gives to its records and their fields.
var plainName = regexp.MustCompile(`^[\w./:-]{0,64}$`)

// nameOfUnknown returns the name of something that the reader does not know. The health page
// and its report show it, so it must not be a text of the user.
func nameOfUnknown(name string) string {
	if !plainName.MatchString(name) || maskName(name) != name {
		return "(not a name)"
	}
	return name
}

// aboutTag is the size from which a text is about more than the tag at its start.
const aboutTag = 1000

var (
	openingTag = regexp.MustCompile(`^<([A-Za-z][\w:.-]*)(\s[^<>]*)?>`)
	// emptyTag is a tag without a text, or a comment.
	emptyTag = regexp.MustCompile(`(?s)^(<[A-Za-z][\w:.-]*(\s[^<>]*)?/>|<!--.*?-->)`)
)

// maxTags bounds how deep the text of a prompt can be in its tags.
const maxTags = 20

// insideTags returns the text in the first tag that has some. Programs that start an agent put
// their prompt between tags such as `<task>`, and those say nothing in a title. A text that
// goes on in the line of its first tag is about the tag, and stays as it is. So does a short
// one that does not close the tag. The end of a long one can be cut.
func insideTags(prompt string) string {
	text := strings.TrimSpace(prompt)
	for depth := range maxTags {
		if empty := emptyTag.FindString(text); empty != "" {
			rest := strings.TrimSpace(text[len(empty):])
			if depth == 0 || rest == "" {
				return text
			}
			text = rest
			continue
		}
		tag := openingTag.FindStringSubmatch(text)
		if len(tag) == 0 {
			return text
		}
		inside, after, closed := strings.Cut(text[len(tag[0]):], "</"+tag[1]+">")
		goesOn := strings.TrimLeft(after, " \t")
		inside, after = strings.TrimSpace(inside), strings.TrimSpace(after)
		switch {
		case !closed && len(inside) < aboutTag, goesOn != "" && !strings.ContainsAny(goesOn[:1], "\r\n<"):
			return text
		case inside != "":
			text = inside
		case after != "":
			text = after
		default:
			return text
		}
	}
	return text
}

// cleanAnswer is clean for the output of an answer, which is prose.
func cleanAnswer(text string) cleanText {
	return maskAndCut(strings.ToValidUTF8(text, "\uFFFD"), proseLimit)
}

// maskAndCut masks the secrets of text and keeps the first three quarters of limit and the
// last quarter.
func maskAndCut(text string, limit int) cleanText {
	c := cleanText{originalBytes: int64(len(text))}
	redactor := redact.NewSecrets()
	head, tail := limit-limit/4, limit/4
	if len(text) <= limit+2*cutMargin {
		c.text = redactor.Redact(text)
		c.masked = redactor.Count()
		if len(c.text) > limit {
			c.text, c.cut = agentlog.LeaveOut(c.text[:head], c.text[len(c.text)-tail:], int64(len(c.text))), true
		}
		return c
	}
	first := redactor.Redact(text[:head+cutMargin])
	first = first[:max(0, min(head, len(first)-cutMargin))]
	last := redactor.Redact(text[len(text)-tail-cutMargin:])
	last = last[max(min(cutMargin, len(last)), len(last)-tail):]
	c.text, c.cut, c.masked = agentlog.LeaveOut(first, last, int64(len(text))), true, redactor.Count()
	return c
}

// add puts a later text of the same step after c.
func (c cleanText) add(next cleanText, limit int) cleanText {
	sum := cleanText{
		text: c.text + "\n\n" + next.text, originalBytes: c.originalBytes + next.originalBytes,
		cut: c.cut || next.cut, masked: c.masked + next.masked,
	}
	if len(sum.text) > limit {
		sum.text, sum.cut = agentlog.LeaveOut(sum.text[:limit-limit/4], sum.text[len(sum.text)-limit/4:], int64(len(sum.text))), true
	}
	return sum
}

// shorten returns the first limit characters of a line.
func shorten(line string, limit int) string {
	count := 0
	for i := range line {
		if count == limit-1 && utf8.RuneCountInString(line[i:]) > 1 {
			return line[:i] + "…"
		}
		count++
	}
	return line
}
