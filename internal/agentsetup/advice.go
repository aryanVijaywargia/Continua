package agentsetup

import (
	"slices"
	"strings"
)

// AdviceHeading is above what AddLines writes. Under a heading of its own, an advice is no part of a list that
// says what an agent must not do.
const AdviceHeading = "## Learned from past sessions"

// Advice is the change that writes a text as a point into an instruction file, or makes the file. project is ""
// for a file of the user.
func Advice(project, file, text string) *Edit {
	return &Edit{Form: AddLines, Project: project, File: file, Lines: "- " + strings.Join(strings.Fields(text), " ") + "\n"}
}

// addLines writes the lines at the end of the part with our heading, and first makes that part at the end of the
// file. Before gets what it wrote above the lines.
func (e *Edit) addLines(text string) (string, error) {
	if copiesOf(text, e.Lines) > 0 {
		return "", ErrAlready
	}
	end := "\n"
	if strings.Contains(text, "\r\n") {
		end = "\r\n"
	}
	e.Lines = strings.TrimRight(e.Lines, "\r\n") + end
	e.Before = ""
	if _, at, isThere := adviceIn(text); isThere {
		if at > 0 && text[at-1] != '\n' {
			e.Before = end
		}
		return text[:at] + e.Before + e.Lines + text[at:], nil
	}
	switch {
	case text == "":
	case strings.HasSuffix(text, "\n"):
		e.Before = end
	default:
		e.Before = end + end
	}
	e.Before += AdviceHeading + end + end
	return text + e.Before + e.Lines, nil
}

// adviceIn finds the part with our heading: where it starts, and the end of its last line with a text.
func adviceIn(text string) (start, end int, isThere bool) {
	lines := strings.SplitAfter(text, "\n")
	hidden := hiddenIn(lines)
	at := 0
	for i, line := range lines {
		name := strings.TrimSpace(line)
		switch {
		case hidden[i] && !isThere:
		case !isThere && name == AdviceHeading:
			start, end, isThere = at, at+len(line), true
		case isThere && !hidden[i] && (strings.HasPrefix(line, "# ") || strings.HasPrefix(line, "## ")):
			return start, end, true
		case isThere && name != "":
			end = at + len(line)
		}
		at += len(line)
	}
	return start, end, isThere
}

// takeLines takes the lines out again, and our heading when nothing else is below it. Without the lines it changes
// nothing: the user took them out or wrote something else there.
func (e *Edit) takeLines(text string, later []*Edit) string {
	lines := strings.TrimRight(e.Lines, "\r\n")
	at := -1
	for from := 0; ; {
		next := strings.Index(text[from:], lines)
		if next < 0 {
			break
		}
		next += from
		if end := next + len(lines); (next == 0 || text[next-1] == '\n') && (end == len(text) || text[end] == '\n' || text[end] == '\r') {
			at = next // The last one: Continua writes at the end.
		}
		from = next + 1
	}
	if at < 0 {
		return text
	}
	end := at + len(lines)
	end += len(text[end:]) - len(strings.TrimPrefix(strings.TrimPrefix(text[end:], "\r"), "\n"))
	from, before := at, e.Before
	left := text[:at] + text[end:]
	start, last, isThere := adviceIn(left)
	switch {
	case isThere && strings.TrimSpace(left[start:last]) == AdviceHeading: // Nothing is below it now.
		if strings.HasSuffix(text[:at], before) && strings.Contains(before, AdviceHeading) {
			from = at - len(before)
		} else if start < at {
			from = start
		}
	case strings.Contains(before, AdviceHeading):
		// Another one is still below our heading. Who goes last takes the heading along.
		if i := slices.IndexFunc(later, func(other *Edit) bool { return other.Form == AddLines }); i >= 0 {
			later[i].Before = before
		}
	}
	gone := text[from:end]
	for _, other := range later {
		switch other.Form {
		case CutLines: // They can have our lines around their place.
			for _, part := range []string{gone, text[at:end]} {
				other.Before, other.After = strings.Replace(other.Before, part, "", 1), strings.Replace(other.After, part, "", 1)
			}
		case AddLines:
			other.IsNew = other.IsNew || e.IsNew
		}
	}
	return text[:from] + text[end:]
}
