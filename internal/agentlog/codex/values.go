package codex

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// A program can run the same command for each path of a list. Newer versions of Codex write each
// command in an item, and for the others only the program says what ran.

// programCommand is a shell command that a program runs, and the folder that it names.
type programCommand struct{ line, folder string }

const (
	maxProgram  = 64 << 10
	maxCommands = 64
	// maxWork is how many bytes of code the reader looks at in one program, each time counted.
	maxWork  = 8 << 20
	maxDepth = 12
	// maxDeclared bounds how many names, loops and functions it knows.
	maxDeclared = 400
	// unknown is in the place of a part of a command that is not known. No name has it.
	unknown = "$unknown"
)

// value is a value of a program: a text, a list or an object.
type value struct {
	text   string
	isText bool
	list   []value
	isList bool
	fields map[string]value
}

func textValue(text string) value { return value{text: text, isText: true} }

// scope has the values of the names that a loop or a function gives.
type scope map[string]value

// evaluator finds the values of a program that has no other input than its own text.
type evaluator struct {
	source, code string
	texts        []text
	declared     map[string][]declaration
	binders      []binder
	found        map[string][][]int
	work         int
}

// spend reports whether the reader can look at this many more bytes.
func (e *evaluator) spend(size int) bool {
	e.work += size
	return e.work <= maxWork
}

// places returns where a pattern with this name in it is.
func (e *evaluator) places(before, name, after string) [][]int {
	key := before + " " + name
	at, ok := e.found[key]
	if !ok && e.spend(16*len(e.code)) {
		at = regexp.MustCompile(before+regexp.QuoteMeta(name)+after).FindAllStringIndex(e.code+" ", maxCommands)
		e.found[key] = at
	}
	return at
}

// declaration is `const name = value`.
type declaration struct {
	pattern    string
	from       int
	start, end int
}

// binder is a loop or a function that gives values to names in its body.
type binder struct {
	pattern    string
	start, end int
	// list is where a loop has its list, and name that of a function which others call.
	listStart, listEnd int
	name               string
}

const (
	word    = `[A-Za-z_$][\w$]*`
	pattern = `(?:` + word + `|\[[\w$\s,]*\]|\{[\w$\s,:]*\})`
)

var (
	declares  = regexp.MustCompile(`(?:^|[^\w$.])(?:const|let|var)\s+(` + pattern + `)\s*=\s*`)
	forOf     = regexp.MustCompile(`\bfor\s*(?:await\s*)?\(\s*(?:const|let|var)\s+(` + pattern + `)\s+of\s+`)
	eachOf    = regexp.MustCompile(`\.\s*(?:map|forEach|flatMap)\s*\(\s*(?:async\s*)?(?:\(\s*(` + pattern + `)\s*(?:,\s*[\w$]+\s*)*\)|(` + word + `))\s*=>`)
	arrow     = regexp.MustCompile(`(?:^|[^\w$.])(?:const|let|var)\s+(` + word + `)\s*=\s*(?:async\s*)?(?:\(\s*(` + pattern + `)\s*(?:,\s*[\w$]+\s*)*\)|(` + word + `))\s*=>`)
	function  = regexp.MustCompile(`\bfunction\s+(` + word + `)\s*\(\s*(` + pattern + `)\s*(?:,\s*[\w$]+\s*)*\)`)
	execCall  = regexp.MustCompile(`\btools\s*\.\s*exec_command\s*\(`)
	onlyWord  = regexp.MustCompile(`^` + word + `$`)
	member    = regexp.MustCompile(`^(.*[\w$)\]])\s*\.\s*(` + word + `)$`)
	atIndex   = regexp.MustCompile(`^(.*[\w$)\]])\s*\[\s*(\d+)\s*\]$`)
	quotes    = regexp.MustCompile(`(?i)^(?:JSON\s*\.\s*stringify|[\w$]*(?:quote|escape)[\w$]*|q|sh|esc)\s*\(`)
	joined    = regexp.MustCompile(`\.\s*join\s*\(\s*`)
	mapped    = regexp.MustCompile(`\.\s*map\s*\(\s*`)
	oneArrow  = regexp.MustCompile(`^(?:\(\s*(` + pattern + `)\s*\)|(` + word + `))\s*=>\s*`)
	fieldName = regexp.MustCompile(`^\s*["']?([\w$-]+)["']?\s*:`)
)

// commandsOf returns the shell commands that a program runs, one for each round of its loops. A
// part that is not known has the text unknown.
func commandsOf(source string) (commands []programCommand) {
	if len(source) > maxProgram || !strings.Contains(source, "SKILL.md") {
		return nil
	}
	e := newEvaluator(source)
	for _, call := range execCall.FindAllStringIndex(e.code, maxCommands) {
		end := closing(e.code, call[1]-1)
		for _, in := range e.scopesAt(call[0], 0) {
			args := e.value(call[1], end, in, 0).fields
			if cmd := args["cmd"]; cmd.isText && len(commands) < maxCommands {
				commands = append(commands, programCommand{cmd.text, args["workdir"].text})
			}
		}
	}
	return commands
}

func newEvaluator(source string) *evaluator {
	e := &evaluator{source: source, declared: map[string][]declaration{}, found: map[string][][]int{}}
	e.code, e.texts = codeOf(source)
	for _, at := range declares.FindAllStringSubmatchIndex(e.code, maxDeclared) {
		d := declaration{pattern: e.code[at[2]:at[3]], from: at[0], start: at[1], end: statementEndAt(e.code, at[1])}
		for _, name := range namesOf(d.pattern) {
			e.declared[name] = append(e.declared[name], d)
		}
	}
	for _, at := range forOf.FindAllStringSubmatchIndex(e.code, maxDeclared) {
		head := closing(e.code, strings.IndexByte(e.code[at[0]:], '(')+at[0])
		e.binders = append(e.binders, binder{
			pattern: e.code[at[2]:at[3]], start: head, end: bodyEnd(e.code, head+1), listStart: at[1], listEnd: head,
		})
	}
	for _, at := range eachOf.FindAllStringSubmatchIndex(e.code, maxDeclared) {
		open := strings.IndexByte(e.code[at[0]:], '(') + at[0]
		e.binders = append(e.binders, binder{
			pattern: firstGroup(e.code, at[2:]), start: at[1], end: closing(e.code, open), listStart: e.operandStart(at[0]), listEnd: at[0],
		})
	}
	for _, at := range arrow.FindAllStringSubmatchIndex(e.code, maxDeclared) {
		e.binders = append(e.binders, binder{name: e.code[at[2]:at[3]], pattern: firstGroup(e.code, at[4:]), start: at[1], end: bodyEnd(e.code, at[1])})
	}
	for _, at := range function.FindAllStringSubmatchIndex(e.code, maxDeclared) {
		e.binders = append(e.binders, binder{name: e.code[at[2]:at[3]], pattern: e.code[at[4]:at[5]], start: at[1], end: bodyEnd(e.code, at[1])})
	}
	slices.SortStableFunc(e.binders, func(a, b binder) int { return a.start - b.start })
	return e
}

// codeOf returns a program with quotes in the place of its texts, templates with code included.
func codeOf(source string) (code string, texts []text) {
	code, texts = splitTexts(source)
	out := []byte(code)
	for _, t := range texts {
		for i := t.start; i < t.end; i++ {
			out[i] = '"'
		}
	}
	return string(out), texts
}

func firstGroup(code string, groups []int) string {
	for i := 0; i+1 < len(groups); i += 2 {
		if groups[i] >= 0 {
			return code[groups[i]:groups[i+1]]
		}
	}
	return ""
}

// closing returns the offset of the bracket that ends the one at the offset, or the end.
func closing(code string, open int) int {
	depth := 0
	for i := open; i < len(code); i++ {
		switch code[i] {
		case '{', '(', '[':
			depth++
		case '}', ')', ']':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return len(code)
}

// bodyEnd returns the end of the block or the statement that starts at the offset.
func bodyEnd(code string, from int) int {
	from = min(from, len(code))
	start := from + len(code[from:]) - len(strings.TrimLeft(code[from:], " \t\r\n"))
	if start < len(code) && code[start] == '{' {
		return closing(code, start)
	}
	return statementEndAt(code, start)
}

// statementEndAt returns the end of the statement or of the part of a list that starts here.
func statementEndAt(code string, from int) int {
	depth := 0
	for i := from; i < len(code); i++ {
		switch code[i] {
		case '{', '(', '[':
			depth++
		case '}', ')', ']':
			depth--
			if depth < 0 {
				return i
			}
		case ';', ',':
			if depth == 0 {
				return i
			}
		case '\n':
			before, after := strings.TrimRight(code[from:i], " \t\r\n"), strings.TrimLeft(code[i:], " \t\r\n")
			goesOn := after != "" && strings.IndexByte(".+?:&|)", after[0]) >= 0
			if depth == 0 && !goesOn && !strings.HasSuffix(before, "+") && !strings.HasSuffix(before, "=>") && strings.TrimSpace(after) != "" && before != "" {
				return i
			}
		}
	}
	return len(code)
}

// operandStart returns the start of the list before `.map(`.
func (e *evaluator) operandStart(end int) int {
	i := len(strings.TrimRight(e.code[:end], " \t\r\n"))
	if i > 0 && e.code[i-1] == ']' {
		depth := 0
		for i--; i >= 0; i-- {
			switch e.code[i] {
			case ']', ')', '}':
				depth++
			case '[', '(', '{':
				depth--
			}
			if depth == 0 {
				return i
			}
		}
		return end
	}
	for i > 0 && (e.code[i-1] == '.' || e.code[i-1] == '$' || e.code[i-1] == '_' || isAlphanumeric(e.code[i-1])) {
		i--
	}
	return i
}

func isAlphanumeric(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// namesOf returns the names in `name`, `[a, b]` or `{a, b: c}`.
func namesOf(pattern string) (names []string) {
	for name := range bindAll(pattern, value{}) {
		names = append(names, name)
	}
	return names
}

// bindAll returns the names of a pattern with their parts of a value.
func bindAll(pattern string, v value) scope {
	names := scope{}
	switch {
	case strings.HasPrefix(pattern, "["):
		for i, name := range strings.Split(strings.Trim(pattern, "[] \t\r\n"), ",") {
			if name = strings.TrimSpace(name); name != "" {
				names[name] = v.at(i)
			}
		}
	case strings.HasPrefix(pattern, "{"):
		for _, part := range strings.Split(strings.Trim(pattern, "{} \t\r\n"), ",") {
			field, name, renamed := strings.Cut(part, ":")
			if !renamed {
				name = field
			}
			if name = strings.TrimSpace(name); name != "" {
				names[name] = v.fields[strings.TrimSpace(field)]
			}
		}
	case pattern != "":
		names[pattern] = v
	}
	return names
}

func (v value) at(i int) value {
	if i < len(v.list) {
		return v.list[i]
	}
	return value{}
}

// scopesAt returns what the loops and functions around a place give to their names, once for each
// round and call.
func (e *evaluator) scopesAt(at, depth int) []scope {
	scopes := []scope{{}}
	if depth > maxDepth || !e.spend(32*len(e.binders)) {
		return nil
	}
	for i := range e.binders {
		b := &e.binders[i]
		if at < b.start || at >= b.end {
			continue
		}
		var next []scope
		for _, outer := range scopes {
			for _, v := range e.given(b, outer, depth) {
				if len(next) >= maxCommands || !e.spend(32*(len(outer)+1)) {
					break
				}
				inner := scope{}
				for name, known := range outer {
					inner[name] = known
				}
				for name, part := range bindAll(b.pattern, v) {
					inner[name] = part
				}
				next = append(next, inner)
			}
		}
		scopes = next
	}
	return scopes
}

// given returns the values of the rounds of a loop, or of the calls of a function.
func (e *evaluator) given(b *binder, outer scope, depth int) []value {
	if b.name == "" {
		return e.value(b.listStart, b.listEnd, outer, depth+1).list
	}
	var values []value
	for _, call := range e.places(`(?:^|[^\w$.])`, b.name, `\s*\(`) {
		if call[1] > b.start && call[0] < b.end || strings.HasSuffix(strings.TrimRight(e.code[:call[0]+1], " \t\r\n"), "function") {
			continue
		}
		end := min(closing(e.code, call[1]-1), statementEndAt(e.code, call[1]))
		for _, in := range e.scopesAt(call[1], depth+1) {
			values = append(values, e.value(call[1], end, in, depth+1))
		}
	}
	for _, call := range e.places(`\.\s*(?:map|forEach|flatMap)\s*\(\s*`, b.name, `\s*\)`) {
		for _, in := range e.scopesAt(call[0], depth+1) {
			values = append(values, e.value(e.operandStart(call[0]), call[0], in, depth+1).list...)
		}
	}
	return values
}

// value returns the value of the code between two places, or one that is not known.
func (e *evaluator) value(start, end int, in scope, depth int) value {
	if depth > maxDepth || start >= end || !e.spend(end-start+32) {
		return value{}
	}
	for start < end && isSpace(e.code[start]) {
		start++
	}
	for start < end && isSpace(e.code[end-1]) {
		end--
	}
	code := e.code[start:end]
	if parts := e.split(start, end, '+'); len(parts) > 1 {
		texts := make([]value, len(parts))
		for i, part := range parts {
			texts[i] = e.value(part[0], part[1], in, depth+1)
		}
		return e.join(texts, "")
	}
	if t := e.textAt(start); t != nil && t.end == end {
		return e.textOf(t, in, depth)
	}
	if code == "" {
		return value{}
	}
	switch isWhole := closing(e.code, start) == end-1; {
	case code[0] == '[' && isWhole:
		return e.listOf(start+1, end-1, in, depth)
	case code[0] == '{' && isWhole:
		return e.objectOf(start+1, end-1, in, depth)
	case code[0] == '(' && isWhole:
		return e.value(start+1, end-1, in, depth+1)
	case onlyWord.MatchString(code):
		return e.named(code, start, in, depth)
	}
	if open := quotes.FindStringIndex(code); len(open) == 2 && closing(e.code, start+open[1]-1) == end-1 {
		inner := e.value(start+open[1], end-1, in, depth+1)
		if !inner.isText {
			return value{}
		}
		return e.quote(inner.text)
	}
	return e.partOf(start, end, in, depth)
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }

// join returns one text of several.
func (e *evaluator) join(values []value, separator string) value {
	texts, size := make([]string, len(values)), 0
	for i := range values {
		texts[i] = values[i].orUnknown()
		size += len(texts[i]) + len(separator)
	}
	if !e.spend(size) {
		return value{}
	}
	return textValue(strings.Join(texts, separator))
}

func (e *evaluator) quote(text string) value {
	if !e.spend(len(text)) {
		return value{}
	}
	quoted, _ := json.Marshal(text) // A text is always valid.
	return textValue(string(quoted))
}

func (v value) orUnknown() string {
	if v.isText {
		return v.text
	}
	return unknown
}

// partOf returns the value of `a.b`, `a[0]`, `a.join(" ")` and `a.map(b => c)`.
func (e *evaluator) partOf(start, end int, in scope, depth int) value {
	code := e.code[start:end]
	if m := member.FindStringSubmatchIndex(code); m != nil {
		of := e.value(start, start+m[3], in, depth+1)
		return of.fields[code[m[4]:m[5]]]
	}
	if m := atIndex.FindStringSubmatchIndex(code); m != nil {
		of := e.value(start, start+m[3], in, depth+1)
		i, _ := strconv.Atoi(code[m[4]:m[5]])
		return of.at(i)
	}
	if m := lastCall(joined, e.code, start, end); m != nil {
		of := e.value(start, m[0], in, depth+1)
		separator := e.value(m[1], end-1, in, depth+1)
		if !of.isList || !separator.isText {
			return value{}
		}
		return e.join(of.list, separator.text)
	}
	if m := lastCall(mapped, e.code, start, end); m != nil {
		of := e.value(start, m[0], in, depth+1)
		return value{isList: of.isList, list: e.mapList(of.list, m[1], end-1, in, depth)}
	}
	return value{}
}

// lastCall returns the place of a method whose call ends this code.
func lastCall(method *regexp.Regexp, code string, start, end int) []int {
	found := method.FindAllStringIndex(code[start:end], maxCommands)
	for _, m := range slices.Backward(found) {
		from, to := start+m[0], start+m[1]
		open := from + strings.IndexByte(code[from:to], '(')
		if closing(code, open) == end-1 {
			return []int{from, to}
		}
	}
	return nil
}

func (e *evaluator) mapList(list []value, start, end int, in scope, depth int) (mapped []value) {
	head := oneArrow.FindStringSubmatchIndex(e.code[start:end])
	for _, v := range list[:min(len(list), maxCommands)] {
		switch code := strings.TrimSpace(e.code[start:end]); {
		case head != nil:
			inner := scope{}
			for name, known := range in {
				inner[name] = known
			}
			for name, part := range bindAll(firstGroup(e.code[start:end], head[2:]), v) {
				inner[name] = part
			}
			mapped = append(mapped, e.value(start+head[1], end, inner, depth+1))
		case v.isText && quotes.MatchString(code+"("):
			mapped = append(mapped, e.quote(v.text))
		default:
			mapped = append(mapped, value{})
		}
	}
	return mapped
}

// named returns the value of a name: that of a loop or a function, or the last one that the
// program gave it before this place. A name that gets another value later is not known.
func (e *evaluator) named(name string, at int, in scope, depth int) value {
	if v, ok := in[name]; ok {
		return v
	}
	declared := e.declared[name]
	if len(declared) == 0 || len(e.places(`(?:^|[^.\w$])`, name, `\s*(?:[-+*/|&?]{0,2}=)[^=>]`)) > len(declared) {
		return value{}
	}
	for _, d := range slices.Backward(declared) {
		if d.from < at && at >= d.end {
			v := e.value(d.start, d.end, in, depth+1)
			return bindAll(d.pattern, v)[name]
		}
	}
	return value{}
}

func (e *evaluator) listOf(start, end int, in scope, depth int) value {
	list := value{isList: true}
	for _, part := range e.split(start, end, ',') {
		code := e.code[part[0]:part[1]]
		if spread := strings.Index(code, "..."); spread >= 0 && strings.TrimSpace(code[:spread]) == "" {
			of := e.value(part[0]+spread+3, part[1], in, depth+1)
			if e.spend(32 * len(of.list)) {
				list.list = append(list.list, of.list...)
			}
			continue
		}
		if strings.TrimSpace(code) != "" {
			list.list = append(list.list, e.value(part[0], part[1], in, depth+1))
		}
	}
	return list
}

func (e *evaluator) objectOf(start, end int, in scope, depth int) value {
	object := value{fields: map[string]value{}}
	for _, part := range e.split(start, end, ',') {
		code := strings.TrimSpace(e.code[part[0]:part[1]])
		// The name can be quoted, and code has no quoted text.
		if name := fieldName.FindStringSubmatchIndex(e.source[part[0]:part[1]]); name != nil {
			key := e.source[part[0]+name[2] : part[0]+name[3]]
			object.fields[key] = e.value(part[0]+name[1], part[1], in, depth+1)
			continue
		}
		if onlyWord.MatchString(code) {
			object.fields[code] = e.named(code, part[0], in, depth+1)
		} else if code != "" { // `...more` and `[key]: x` can set any field.
			object.fields = map[string]value{}
		}
	}
	return object
}

// split returns the parts of the code between the separators that are in no bracket.
func (e *evaluator) split(start, end int, separator byte) (parts [][2]int) {
	depth, from := 0, start
	for i := start; i < end; i++ {
		switch c := e.code[i]; c {
		case '{', '(', '[':
			depth++
		case '}', ')', ']':
			depth--
		case separator:
			if depth == 0 {
				parts = append(parts, [2]int{from, i})
				from = i + 1
			}
		}
	}
	return append(parts, [2]int{from, end})
}

func (e *evaluator) textAt(start int) *text {
	i, found := slices.BinarySearchFunc(e.texts, start, func(t text, at int) int { return t.start - at })
	if !found {
		return nil
	}
	return &e.texts[i]
}

// textOf returns a string literal with the values of the parts that a template has.
func (e *evaluator) textOf(t *text, in scope, depth int) value {
	if t.ok {
		return textValue(t.value)
	}
	if t.end <= t.start+1 || e.source[t.start] != '`' {
		return value{}
	}
	var out strings.Builder
	for i := t.start + 1; i < t.end-1; {
		switch rest := e.source[i : t.end-1]; {
		case rest[0] == '\\' && len(rest) > 1:
			i += 1 + max(1, unescape(&out, rest[1:]))
		case strings.HasPrefix(rest, "${"):
			end := closing(rest, 1)
			v := e.inTemplate(rest[2:max(2, end)], t.start, in, depth)
			if text := v.orUnknown(); e.spend(len(text)) {
				out.WriteString(text)
			}
			i += min(end+1, len(rest))
		default:
			out.WriteByte(rest[0])
			i++
		}
	}
	return textValue(out.String())
}

// inTemplate returns the value of an expression in a template. The names are those of the place
// where the template is.
func (e *evaluator) inTemplate(source string, at int, in scope, depth int) value {
	inner := &evaluator{source: source, work: e.work}
	inner.code, inner.texts = codeOf(source)
	known := scope{}
	for _, name := range names.FindAllString(inner.code, maxCommands) {
		known[name] = e.named(name, at, in, depth+1)
	}
	v := inner.value(0, len(source), known, depth+1)
	e.work = max(e.work, inner.work)
	return v
}

var names = regexp.MustCompile(word)
