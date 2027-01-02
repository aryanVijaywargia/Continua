package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/aryanvijaywargia/continua/internal/engine/journal"
)

// The two ends of a template in a text.
const (
	templateStart = "{{"
	templateEnd   = "}}"
)

// The values that a template can name.
const (
	rootArgs   = "args"
	rootResult = "result"
)

// template is a text of the arguments of an undo that has at least one reference. A reference is
//
//	{{args PATH}} or {{result PATH}}
//
// without the space, where PATH is that of ParsePath without its $, or nothing for the whole
// value: {{args.repo}}, {{result.items[0].id}}, {{args["a key"]}}, {{result}}. Nothing else can
// follow a {{: there are no spaces, functions or defaults, and no escape for a literal {{.
//
// A template that is one reference and no more gives the value with its type: a number stays a
// number, with all its digits. In a longer text, the value has to be a text, a number, true or
// false, and the result is a text.
type template []templatePart

// templatePart is a literal text, or a reference when root is set.
type templatePart struct {
	text string
	// root is rootArgs or rootResult. text is then the reference with its braces.
	root string
	path Path
}

func parseTemplate(text string) (template, error) {
	var t template
	for text != "" {
		literal, rest, found := strings.Cut(text, templateStart)
		if literal != "" {
			t = append(t, templatePart{text: literal})
		}
		if !found {
			break
		}
		part, after, ok := cutReference(rest)
		if !ok {
			return nil, errors.New(`has a {{ that does not start a template. A template is {{args.key}}, {{result.list[0].id}} or ` +
				`{{args["a key"]}}, without spaces, and a text cannot have {{ for something else`)
		}
		if part.path.hasReplacement() {
			return nil, errors.New("has a template whose key " + notUnicode)
		}
		t, text = append(t, part), after
	}
	return t, nil
}

// cutReference cuts a reference from the start of text, which follows its {{.
func cutReference(text string) (part templatePart, after string, ok bool) {
	for _, root := range []string{rootArgs, rootResult} {
		steps, found := strings.CutPrefix(text, root)
		if !found {
			continue
		}
		path, rest := cutPath(steps)
		after, ok = strings.CutPrefix(rest, templateEnd)
		name := text[:len(text)-len(rest)]
		return templatePart{text: templateStart + name + templateEnd, root: root, path: path},
			after, ok && !strings.ContainsFunc(name, invisible)
	}
	return templatePart{}, "", false
}

// filler writes the arguments of an undo as JSON, with the values of a completed call. Its
// errors go on "could not fill the arguments: ", for a user. They name the reference and never
// its value.
type filler struct {
	args func() (any, error)
	// result fails when the result of the call has no JSON to read.
	result func() (any, error)
	out    bytes.Buffer
}

// write writes v, a value that parser.undoArgs read.
func (f *filler) write(v any) error {
	switch v := v.(type) {
	case template:
		return f.fill(v)
	case map[string]any:
		f.out.WriteByte('{')
		for i, key := range slices.Sorted(maps.Keys(v)) {
			if i > 0 {
				f.out.WriteByte(',')
			}
			if err := f.encode(key); err != nil {
				return err
			}
			f.out.WriteByte(':')
			if err := f.write(v[key]); err != nil {
				return err
			}
		}
		f.out.WriteByte('}')
	case []any:
		f.out.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				f.out.WriteByte(',')
			}
			if err := f.write(item); err != nil {
				return err
			}
		}
		f.out.WriteByte(']')
	default:
		return f.encode(v)
	}
	return nil
}

func (f *filler) fill(t template) error {
	if len(t) == 1 {
		value, err := f.value(&t[0])
		if err != nil {
			return err
		}
		return f.encode(value)
	}
	var text strings.Builder
	for i := range t {
		part := &t[i]
		if part.root == "" {
			text.WriteString(part.text)
			continue
		}
		value, err := f.value(part)
		if err != nil {
			return err
		}
		switch value := value.(type) {
		case string:
			text.WriteString(value)
		case json.Number, bool:
			fmt.Fprint(&text, value)
		default:
			return fmt.Errorf("%s is a list or an object, which cannot go inside a text", part.text)
		}
		if text.Len() > journal.MaxPayloadBytes {
			return errUndoTooLarge
		}
	}
	return f.encode(text.String())
}

var errUndoTooLarge = errors.New("they are over 8 MiB")

// value returns the value of a reference. A value that is null or empty is an error: the undo
// could then act on more than the call did, such as on each issue in place of one. So is a value
// that may not be the one of the call, because encoding/json reads what is not Unicode as U+FFFD.
func (f *filler) value(ref *templatePart) (any, error) {
	root, name := f.args, "the arguments of the call have"
	if ref.root == rootResult {
		root, name = f.result, "the result of the call has"
	}
	value, err := root()
	if err != nil {
		return nil, fmt.Errorf("%s needs a value, but %w", ref.text, err)
	}
	value, found := ref.path.lookup(value)
	if !found {
		return nil, fmt.Errorf("%s no value for %s", name, ref.text)
	}
	if isEmpty(value) {
		return nil, fmt.Errorf("the value of %s is null or empty", ref.text)
	}
	if hasReplacement(value) {
		return nil, fmt.Errorf("the value of %s has a character that is not valid Unicode, or U+FFFD in its place", ref.text)
	}
	return value, nil
}

func isEmpty(value any) bool {
	switch value := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(value) == ""
	case []any:
		return len(value) == 0
	case map[string]any:
		return len(value) == 0
	}
	return false
}

// hasReplacement reports whether a text or a key in the value has U+FFFD.
func hasReplacement(value any) bool {
	switch value := value.(type) {
	case string:
		return strings.ContainsRune(value, utf8.RuneError)
	case []any:
		return slices.ContainsFunc(value, hasReplacement)
	case map[string]any:
		for key, item := range value {
			if hasReplacement(key) || hasReplacement(item) {
				return true
			}
		}
	}
	return false
}

// encode writes a value as JSON. It checks the size after each value, because a short document
// can name a large value many times.
func (f *filler) encode(value any) error {
	encoder := json.NewEncoder(&f.out)
	encoder.SetEscapeHTML(false) // keeps the size of the value
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("they cannot be written as JSON: %w", err)
	}
	if f.out.Len() > journal.MaxPayloadBytes {
		return errUndoTooLarge
	}
	return nil
}
