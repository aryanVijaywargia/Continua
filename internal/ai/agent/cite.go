package agent

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/aryanvijaywargia/continua/internal/ai/redact"
	"github.com/aryanvijaywargia/continua/internal/tools"
)

// maxCitation bounds the text between [[ and ]] that can be a citation.
const maxCitation = 400

// unverified marks a citation whose id no tool result holds: [[unverified:span:a/b]]. A
// client shows only [[trace:…]], [[span:…]], [[session:…]] and [[run:…]] as evidence.
const unverified = "unverified:"

var citationStart = regexp.MustCompile(`(?i)^\s*(trace|span|session|run)\s*:\s*`)

// entityKey names an entity: trace is empty except for a span, whose id is unique only in
// its trace.
type entityKey struct {
	kind, trace, id string
}

func keyOf(ref *tools.Ref) entityKey {
	key := entityKey{kind: ref.Kind, id: ref.ID}
	if ref.Kind == "span" {
		key.trace = ref.TraceID
	}
	return key
}

// ledger holds the entities that the tool results of a thread named: the only ids that
// an answer can cite. The goroutine of the run alone uses it.
type ledger struct {
	refs map[entityKey]tools.Ref
	// order has a key for each time that a result or an answer named the entity.
	order []entityKey
	// cited are the entities that this run cited.
	cited map[entityKey]bool
}

func newLedger() *ledger {
	return &ledger{refs: map[entityKey]tools.Ref{}, cited: map[entityKey]bool{}}
}

// add takes the latest name and status of each entity. Not every result has both.
func (l *ledger) add(refs []tools.Ref) {
	for _, ref := range refs {
		key := keyOf(&ref)
		known := l.refs[key]
		l.order = append(l.order, key)
		ref.Name, ref.Status = cmp.Or(ref.Name, known.Name), cmp.Or(ref.Status, known.Status)
		l.refs[key] = ref
	}
}

// latest returns the n entities that were named last, the last one at the end.
func (l *ledger) latest(n int) []tools.Ref {
	var refs []tools.Ref
	seen := map[entityKey]bool{}
	for _, key := range slices.Backward(l.order) {
		if len(refs) == n {
			break
		}
		if !seen[key] {
			seen[key] = true
			refs = append(refs, l.refs[key])
		}
	}
	slices.Reverse(refs)
	return refs
}

// checked is model text with its citations checked.
type checked struct {
	text string
	// rest is the end of the text that may be the start of a citation. The caller puts it
	// before the next text.
	rest string
	// cited are the entities that the text cites for the first time in the run.
	cited []tools.Ref
	// bad counts the citations that the ledger does not hold.
	bad int64
}

// check rewrites the citations in text: a known one to its full form, an unknown one to
// [[unverified:…]]. A known one whose id holds a placeholder of the redaction is
// unverified too, because nobody can look it up, but it is not bad: the model copied what
// it read. final reports that no text follows, so nothing is held back.
func (l *ledger) check(text string, final bool) checked {
	var out checked
	var b strings.Builder
	for {
		start := strings.Index(text, "[[")
		if start < 0 {
			if !final && strings.HasSuffix(text, "[") {
				text, out.rest = text[:len(text)-1], "["
			}
			b.WriteString(text)
			out.text = b.String()
			return out
		}
		b.WriteString(text[:start])
		text = text[start:]
		body, after, closed := strings.Cut(text[2:], "]]")
		// The "]" of an id that ends with one, such as [EMAIL_1], comes before the "]]".
		open := closed && strings.Count(body, "[") > strings.Count(body, "]")
		if open && strings.HasPrefix(after, "]") {
			body, after = body+"]", after[1:]
		}
		broken := len(body) > maxCitation || strings.Contains(body, "[[") || strings.Contains(body, "\n")
		if (!closed || open && after == "") && !broken && !final {
			out.text, out.rest = b.String(), text
			return out
		}
		if closed && !broken {
			if key, ok := l.find(body); ok {
				text = after
				if len(redact.FindPlaceholders(citation(key))) > 0 {
					b.WriteString("[[" + unverified + strings.TrimSpace(body) + "]]")
					continue
				}
				b.WriteString(citation(key))
				if !l.cited[key] {
					l.cited[key] = true
					out.cited = append(out.cited, l.refs[key])
				}
				continue
			}
		}
		if citationStart.MatchString(body) {
			out.bad++
			b.WriteString("[[" + unverified)
			text = text[2:]
			continue
		}
		b.WriteString("[")
		text = text[1:]
	}
}

// find returns the entity that the text of a citation names. Models shorten citations, so
// it also takes a span without its trace, and an id without a kind, when only one entity
// has the id.
func (l *ledger) find(body string) (entityKey, bool) {
	kind := ""
	id := strings.TrimSpace(body)
	if m := citationStart.FindStringSubmatch(body); m != nil {
		kind = strings.ToLower(m[1])
		id = strings.TrimSpace(body[len(m[0]):])
		key := entityKey{kind: kind, id: id}
		if kind == "span" {
			key.trace, key.id, _ = strings.Cut(id, "/")
		}
		if _, ok := l.refs[key]; ok {
			return key, true
		}
		if kind != "span" {
			return entityKey{}, false
		}
	}
	var match entityKey
	matches := 0
	for key := range l.refs {
		if key.id == id && (kind == "" || key.kind == kind) {
			match = key
			matches++
		}
	}
	return match, matches == 1
}

func citation(key entityKey) string {
	if key.kind == "span" {
		return "[[span:" + key.trace + "/" + key.id + "]]"
	}
	return "[[" + key.kind + ":" + key.id + "]]"
}
