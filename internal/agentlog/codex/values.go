package codex

import (
	"bytes"
	"encoding/json"
	"maps"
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
	maxWork = 8 << 20
	// maxDeclared bounds how many names, loops and functions it knows.
	maxDeclared = 400
	maxDepth    = 16
	// unknown is in the place of a part of a command that is not known. No name has it.
	unknown = "$unknown"
)

// value is a value of a program: a text, a number, a list or an object. One that is not known
// is empty.
type value struct {
	text     string
	isText   bool
	isNumber bool
	list     []value
	isList   bool
	fields   map[string]value
}

func textValue(text string) value { return value{text: text, isText: true} }

func numberValue(n int) value { return value{text: strconv.Itoa(n), isText: true, isNumber: true} }

func (v value) isKnown() bool { return v.isText || v.isList || v.fields != nil }

func (v value) orUnknown() string {
	if v.isText {
		return v.text
	}
	return unknown
}

func (v value) at(i int) value {
	if i >= 0 && i < len(v.list) {
		return v.list[i]
	}
	return value{}
}

// entries returns the keys of a list or an object, and their values.
func (v value) entries() (keys, values []value) {
	for i := range v.list {
		keys, values = append(keys, numberValue(i)), append(values, v.list[i])
	}
	for _, name := range slices.Sorted(maps.Keys(v.fields)) {
		keys, values = append(keys, textValue(name)), append(values, v.fields[name])
	}
	return keys, values
}

// span is a part of the code.
type span struct{ start, end int }

// scope has the values that loops and functions give to names.
type scope map[string]bound

// bound is a value that a name has from this place on.
type bound struct {
	value
	from int
}

// declaration is `const pattern = value`. Its names are known in its block.
type declaration struct {
	pattern, value span
	since, until   int
}

// block is the body of a loop or a function, and the names that it gets.
type block struct {
	body   span
	params []span
	// list is what a loop or `.map()` goes through, and keys is true for one that gets its keys.
	list   span
	isLoop bool
	keys   bool
	// from is the start of a function, and name what the program calls it.
	from int
	name string
}

// evaluator finds the values in a program that has no other input than its own text.
type evaluator struct {
	// code has quotes in the place of texts, and shown has the texts, but no comments.
	source, code, shown string
	texts               []text
	declared            map[string][]declaration
	blocks              []block
	assigned, called    map[string][][]int
	work                int
}

// commandsOf returns the shell commands that a program runs, one for each round of its loops. A
// part that is not known has the text unknown.
func commandsOf(source string) (commands []programCommand) {
	if len(source) > maxProgram || !strings.Contains(source, "SKILL.md") {
		return nil
	}
	e := newEvaluator(source)
	for _, call := range execCall.FindAllStringIndex(e.code, maxCommands) {
		args := span{call[1], closing(e.code, call[1]-1)}
		for _, in := range e.scopesAt(call[0], 0) {
			fields := e.value(args, in, 0).fields
			if cmd := fields["cmd"]; cmd.isText && len(commands) < maxCommands {
				commands = append(commands, programCommand{cmd.text, fields["workdir"].text})
			}
		}
	}
	return commands
}

const word = `[A-Za-z_$][\w$]*`

var (
	execCall = regexp.MustCompile(`\btools\s*\.\s*exec_command\s*\(`)
	declares = regexp.MustCompile(`(?:^|[^\w$.])(?:const|let|var)\s`)
	loopHead = regexp.MustCompile(`\bfor\s*(?:await\s*)?\(\s*$`)
	loopKind = regexp.MustCompile(`^\s*(of|in)\b`)
	upTo     = regexp.MustCompile(`^\s*;\s*` + word + `\s*<\s*([^;]*?)\s*\.\s*length\s*;`)
	function = regexp.MustCompile(`(?:^|[^\w$.])function\s*(` + word + `)?\s*\(`)
	arrow    = regexp.MustCompile(`=>`)
	nameOf   = regexp.MustCompile(`(` + word + `)\s*=\s*(?:async\s*)?$`)
	eachOf   = regexp.MustCompile(`\.\s*(?:map|forEach|flatMap)\s*\(\s*(?:async\s*)?$`)

	startWord  = regexp.MustCompile(`^` + word)
	endWord    = regexp.MustCompile(word + `$`)
	onlyWord   = regexp.MustCompile(`^` + word + `$`)
	onlyNumber = regexp.MustCompile(`^\d{1,9}$`)
	awaits     = regexp.MustCompile(`^await\b`)
	member     = regexp.MustCompile(`\s*\??\.\s*(` + word + `)$`)
	fieldName  = regexp.MustCompile(`^\s*["']?([\w$-]+)["']?\s*:`)
	givesBack  = regexp.MustCompile(`(?:^|[^\w$.])return\b`)
	quotes     = regexp.MustCompile(`(?i)^(?:[\w$]*(?:quote|escape)[\w$]*|q|sh|esc)$`)
)

func newEvaluator(source string) *evaluator {
	e := &evaluator{source: source, declared: map[string][]declaration{}, assigned: map[string][][]int{}, called: map[string][][]int{}}
	code, shown := []byte(source), []byte(source)
	e.read(code, shown, span{0, len(source)}, 0)
	e.code, e.shown = string(code), string(shown)
	slices.SortFunc(e.texts, func(a, b text) int { return a.start - b.start })
	for _, at := range declares.FindAllStringIndex(e.code, maxDeclared) {
		e.declare(at[1])
	}
	for _, at := range arrow.FindAllStringIndex(e.code, maxDeclared) {
		end := trimmedEnd(e.code, at[0])
		start := e.nameStart(end)
		params := []span{{start, end}}
		if end > 0 && e.code[end-1] == ')' {
			start = opening(e.code, end-1)
			params = e.split(span{start + 1, end - 1}, ',')
		}
		e.addFunction(start, "", params, span{at[1], bodyEnd(e.code, at[1])})
	}
	for _, at := range function.FindAllStringSubmatchIndex(e.code, maxDeclared) {
		name := ""
		if at[2] >= 0 {
			name = e.code[at[2]:at[3]]
		}
		end := closing(e.code, at[1]-1)
		start := at[0] + strings.Index(e.code[at[0]:at[1]], "function")
		e.addFunction(start, name, e.split(span{at[1], end}, ','), span{end, bodyEnd(e.code, end+1)})
	}
	slices.SortStableFunc(e.blocks, func(a, b block) int { return a.body.start - b.body.start })
	return e
}

// read puts quotes in the place of the texts in a part of the code. The code in a template stays.
func (e *evaluator) read(code, shown []byte, s span, depth int) {
	blanked, texts := splitTexts(e.source[s.start:s.end])
	copy(code[s.start:], blanked)
	copy(shown[s.start:], blanked)
	for _, t := range texts {
		t.start, t.end = t.start+s.start, t.end+s.start
		copy(shown[t.start:t.end], e.source[t.start:t.end])
		for i := t.start; i < t.end; i++ {
			code[i] = '"'
		}
		inner := t.parts
		t.parts = nil
		for _, part := range inner {
			part = span{part.start + s.start, part.end + s.start}
			if depth < maxDepth {
				t.parts = append(t.parts, part)
				code[part.start-1], code[part.end] = '{', '}'
				e.read(code, shown, part, depth+1)
			}
		}
		e.texts = append(e.texts, t)
	}
}

// declare notes the names after `const`, and the loop when it is that of one.
func (e *evaluator) declare(at int) {
	before := endOf(e.code[:at])
	before = strings.TrimRight(before, " \t\r\n")
	before = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(before, "const"), "let"), "var")
	isLoop := loopHead.MatchString(before)
	for range maxCommands {
		pattern := e.patternAt(at)
		if pattern.start == pattern.end {
			return
		}
		rest := pattern.end + len(e.code[pattern.end:]) - len(strings.TrimLeft(e.code[pattern.end:], " \t\r\n"))
		if kind := loopKind.FindStringSubmatchIndex(e.code[pattern.end:]); isLoop && kind != nil {
			head := closingAfter(e.code, pattern.end)
			e.blocks = append(e.blocks, block{
				body: span{head, bodyEnd(e.code, head+1)}, params: []span{pattern},
				isLoop: true, list: span{pattern.end + kind[1], head}, keys: e.code[pattern.end+kind[2]] == 'i',
			})
			return
		}
		if rest >= len(e.code) || e.code[rest] != '=' {
			return
		}
		d := declaration{pattern: pattern, value: span{rest + 1, endOfStatement(e.code, rest+1)}}
		d.since, d.until = opening(e.code, pattern.start), closingAfter(e.code, d.value.end)
		names := scope{}
		e.bind(pattern, value{}, names, 0, 0)
		for name := range names {
			e.declared[name] = append(e.declared[name], d)
		}
		if isLoop {
			head := d.until
			if list := upTo.FindStringSubmatchIndex(e.code[d.value.end:head]); list != nil {
				e.blocks = append(e.blocks, block{
					body: span{head, bodyEnd(e.code, head+1)}, params: []span{pattern},
					isLoop: true, list: span{d.value.end + list[2], d.value.end + list[3]}, keys: true,
				})
			}
			return
		}
		if d.value.end >= len(e.code) || e.code[d.value.end] != ',' {
			return
		}
		at = d.value.end + 1
	}
}

// patternAt returns `name`, `[a, b]` or `{a, b: c}` at this place.
func (e *evaluator) patternAt(at int) span {
	start := at + len(e.code[at:]) - len(strings.TrimLeft(e.code[at:], " \t\r\n"))
	if start < len(e.code) && (e.code[start] == '[' || e.code[start] == '{') {
		return span{start, min(closing(e.code, start)+1, len(e.code))}
	}
	return span{start, start + len(startWord.FindString(e.code[start:]))}
}

// nameStart returns the start of the name that ends here.
func (e *evaluator) nameStart(end int) int {
	return end - len(endWord.FindString(endOf(e.code[:end])))
}

func (e *evaluator) addFunction(start int, name string, params []span, body span) {
	b := block{from: start, name: name, params: params, body: body}
	before := endOf(e.code[:start])
	if async := strings.TrimSuffix(strings.TrimRight(before, " \t\r\n"), "async"); len(async) < len(strings.TrimRight(before, " \t\r\n")) {
		b.from -= len(before) - len(async)
	}
	if each := eachOf.FindStringIndex(before); each != nil {
		end := start - len(before) + each[0]
		b.isLoop, b.list = true, span{e.operandStart(end), end}
	} else if found := nameOf.FindStringSubmatch(before); found != nil && name == "" {
		b.name = found[1]
	}
	e.blocks = append(e.blocks, b)
}

// operandStart returns the start of the value that ends here, such as the list before `.map(`.
func (e *evaluator) operandStart(end int) int {
	for {
		end = trimmedEnd(e.code, end)
		start := end
		for start > 0 && (e.code[start-1] == ']' || e.code[start-1] == ')') {
			start = opening(e.code, start-1)
		}
		start = e.nameStart(start)
		before := trimmedEnd(e.code, start)
		if start == end || before == 0 || e.code[before-1] != '.' {
			return start
		}
		end = before - 1
		if end > 0 && e.code[end-1] == '?' {
			end--
		}
	}
}

func trimmedEnd(code string, end int) int { return len(strings.TrimRight(code[:end], " \t\r\n")) }

// closing returns the place of the bracket that ends the one at this place, or the end.
func closing(code string, open int) int { return closingAfter(code, open+1) }

// closingAfter returns the place of the first bracket that ends one before this place.
func closingAfter(code string, from int) int {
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
		}
	}
	return len(code)
}

// opening returns the place of the last bracket before this place that has no end there, or 0.
func opening(code string, at int) int {
	depth := 0
	for i := at - 1; i > 0; i-- {
		switch code[i] {
		case '}', ')', ']':
			depth++
		case '{', '(', '[':
			depth--
			if depth < 0 {
				return i
			}
		}
	}
	return 0
}

// bodyEnd returns the end of the block or the statement that starts here.
func bodyEnd(code string, from int) int {
	from = min(from, len(code))
	start := from + len(code[from:]) - len(strings.TrimLeft(code[from:], " \t\r\n"))
	if start < len(code) && code[start] == '{' {
		return closing(code, start)
	}
	return endOfStatement(code, start)
}

// endOfStatement returns the end of the statement, or of the part of a list, that starts here.
func endOfStatement(code string, from int) int {
	depth, last := 0, -1
	for i := from; i < len(code); i++ {
		switch c := code[i]; c {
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
		case ' ', '\t', '\r':
			continue
		case '\n':
			next := i + len(code[i:]) - len(strings.TrimLeft(code[i:], " \t\r\n"))
			switch {
			case depth > 0 || last < 0 || next == len(code):
			case strings.IndexByte("+=?:&|.", code[last]) >= 0 || strings.HasSuffix(code[from:last+1], "=>"):
			case strings.IndexByte("+?:&|.", code[next]) >= 0:
			default:
				return i
			}
			i = next - 1
			continue
		}
		last = i
	}
	return len(code)
}

// spend reports whether the reader can look at this many more bytes.
func (e *evaluator) spend(size int) bool {
	e.work += size
	return e.work <= maxWork
}

// places returns where a pattern with this name in it is.
func (e *evaluator) places(known map[string][][]int, before, name, after string) [][]int {
	at, ok := known[name]
	if !ok && e.spend(16*len(e.code)) {
		at = regexp.MustCompile(before+regexp.QuoteMeta(name)+after).FindAllStringIndex(e.code+" ", maxCommands)
		known[name] = at
	}
	return at
}

// split returns the parts of the code between the separators that are in no bracket.
func (e *evaluator) split(s span, separator byte) (parts []span) {
	depth, from := 0, s.start
	for i := s.start; i < s.end; i++ {
		switch c := e.code[i]; c {
		case '{', '(', '[':
			depth++
		case '}', ')', ']':
			depth--
		case separator:
			if depth == 0 {
				parts = append(parts, span{from, i})
				from = i + 1
			}
		}
	}
	return append(parts, span{from, max(from, s.end)})
}

func (e *evaluator) trim(s span) span {
	code := e.code[s.start:max(s.start, s.end)]
	start := s.start + len(code) - len(strings.TrimLeft(code, " \t\r\n"))
	return span{start, max(start, trimmedEnd(e.code, s.end))}
}

// bind gives the names of a pattern their parts of a value, from the place at.
func (e *evaluator) bind(pattern span, v value, to scope, at, depth int) {
	if depth > maxDepth || !e.spend(pattern.end-pattern.start+32) {
		return
	}
	name := e.split(pattern, '=')[0]
	if name.end < pattern.end && !v.isKnown() && at > 0 {
		v = e.value(span{name.end + 1, pattern.end}, to, depth+1)
	}
	name = e.trim(name)
	code := e.code[name.start:name.end]
	switch {
	case code == "":
	case code[0] == '[':
		for i, part := range e.split(span{name.start + 1, name.end - 1}, ',') {
			e.bind(part, v.at(i), to, at, depth+1)
		}
	case code[0] == '{':
		for _, part := range e.split(span{name.start + 1, name.end - 1}, ',') {
			field := e.trim(span{part.start, min(e.split(part, ':')[0].end, e.split(part, '=')[0].end)})
			inner := part
			if field.end < part.end {
				if after := e.trim(span{field.end, part.end}); e.code[after.start] == ':' {
					inner.start = after.start + 1
				}
			}
			e.bind(inner, v.fields[e.code[field.start:field.end]], to, at, depth+1)
		}
	case onlyWord.MatchString(code):
		to[code] = bound{v, at}
	}
}

// scopesAt returns what the loops and functions around a place give to their names, once for each
// round and call.
func (e *evaluator) scopesAt(at, depth int) []scope {
	scopes := []scope{{}}
	if depth > maxDepth || !e.spend(32*len(e.blocks)) {
		return nil
	}
	for i := range e.blocks {
		b := &e.blocks[i]
		if at < b.body.start || at >= b.body.end {
			continue
		}
		var next []scope
		for _, outer := range scopes {
			for _, args := range e.given(b, outer, depth) {
				if len(next) >= maxCommands || !e.spend(32*(len(outer)+1)) {
					break
				}
				next = append(next, e.enter(b, args, outer, depth))
			}
		}
		scopes = next
	}
	return scopes
}

// enter returns the values of the names in a block that gets these arguments.
func (e *evaluator) enter(b *block, args []value, outer scope, depth int) scope {
	inner := maps.Clone(outer)
	for i, param := range b.params {
		e.bind(param, (value{list: args}).at(i), inner, b.body.start, depth+1)
	}
	return inner
}

// given returns the arguments of each round of a loop, or of each call of a function. When these
// are not known, it returns one without arguments, because the commands of the block still run.
func (e *evaluator) given(b *block, outer scope, depth int) (all [][]value) {
	if b.isLoop {
		return e.rounds(b.list, b.keys, outer, depth)
	}
	if b.name == "" {
		return [][]value{nil}
	}
	uses := e.places(e.called, `(?:^|[^\w$.])`, b.name, `(?:\s*[(),;]|\s|\]|\}|$)`)
	others := 0
	for _, use := range uses {
		start := use[0] + strings.Index(e.code[use[0]:], b.name)
		end := start + len(b.name)
		rest := strings.TrimLeft(e.code[end:], " \t\r\n")
		before := endOf(e.code[:start])
		switch {
		case start >= b.body.start && start < b.body.end, strings.HasPrefix(rest, "=") && !strings.HasPrefix(rest, "=="),
			strings.HasSuffix(strings.TrimRight(before, " \t\r\n"), "function"):
		case strings.HasPrefix(rest, "("):
			open := len(e.code) - len(rest)
			args := span{open + 1, closing(e.code, open)}
			if !e.spend(args.end - args.start) {
				return all
			}
			for _, in := range e.scopesAt(start, depth+1) {
				all = append(all, e.values(args, in, depth))
			}
		case eachOf.MatchString(before):
			list := start - len(before) + eachOf.FindStringIndex(before)[0]
			for _, in := range e.scopesAt(start, depth+1) {
				all = append(all, e.rounds(span{e.operandStart(list), list}, false, in, depth)...)
			}
		default:
			others++
		}
	}
	if len(all) == 0 && others > 0 {
		return [][]value{nil}
	}
	return all
}

// rounds returns the arguments of each round through a list: its part and the number of it.
func (e *evaluator) rounds(list span, isKeys bool, in scope, depth int) (all [][]value) {
	of := e.value(list, in, depth+1)
	if !of.isKnown() {
		return [][]value{nil}
	}
	keys, values := of.entries()
	for i := range keys[:min(len(keys), maxCommands)] {
		if isKeys {
			all = append(all, []value{keys[i]})
		} else {
			all = append(all, []value{values[i], keys[i]})
		}
	}
	return all
}

// values returns the values of a list of arguments.
func (e *evaluator) values(s span, in scope, depth int) (all []value) {
	for _, part := range e.split(s, ',') {
		part = e.trim(part)
		code := e.code[part.start:part.end]
		if strings.HasPrefix(code, "...") {
			if of := e.value(span{part.start + 3, part.end}, in, depth+1); e.spend(32 * len(of.list)) {
				all = append(all, of.list...)
			}
		} else if code != "" {
			all = append(all, e.value(part, in, depth+1))
		}
	}
	return all
}

// value returns the value of a part of the code, or one that is not known.
func (e *evaluator) value(s span, in scope, depth int) value {
	if depth > maxDepth || s.start >= s.end || !e.spend(s.end-s.start+32) {
		return value{}
	}
	s = e.trim(s)
	code := e.code[s.start:s.end]
	if awaits.MatchString(code) {
		s = e.trim(span{s.start + len("await"), s.end})
		code = e.code[s.start:s.end]
	}
	for _, or := range []byte("|?") { // `a || b` and `a ?? b`
		if parts := e.split(s, or); len(parts) > 2 && parts[1].start == parts[1].end {
			if v := e.value(parts[0], in, depth+1); v.isKnown() {
				return v
			}
			return e.value(span{parts[2].start, s.end}, in, depth+1)
		}
	}
	if parts := e.split(s, '+'); len(parts) > 1 {
		return e.sum(parts, in, depth)
	}
	if t := e.textAt(s.start); t != nil && t.end == s.end {
		return e.textOf(t, in, depth)
	}
	switch {
	case code == "":
		return value{}
	case onlyNumber.MatchString(code):
		return value{text: code, isText: true, isNumber: true}
	case onlyWord.MatchString(code):
		return e.named(code, s.start, in, depth)
	}
	switch isWhole := closing(e.code[:s.end], s.start) == s.end-1; {
	case code[0] == '[' && isWhole:
		return value{isList: true, list: e.values(span{s.start + 1, s.end - 1}, in, depth)}
	case code[0] == '{' && isWhole:
		return e.objectOf(span{s.start + 1, s.end - 1}, in, depth)
	case code[0] == '(' && isWhole:
		return e.value(span{s.start + 1, s.end - 1}, in, depth+1)
	}
	if m := member.FindStringSubmatchIndex(endOf(code)); m != nil {
		shift := s.end - len(endOf(code))
		return e.value(span{s.start, shift + m[0]}, in, depth+1).fields[e.code[shift+m[2]:shift+m[3]]]
	}
	open := max(s.start, opening(e.code, s.end-1))
	inner, before := span{open + 1, s.end - 1}, e.trim(span{s.start, open})
	if open == s.start {
		return value{}
	}
	switch code[len(code)-1] {
	case ']':
		of, key := e.value(before, in, depth+1), e.value(inner, in, depth+1)
		if i, err := strconv.Atoi(key.text); err == nil && of.isList {
			return of.at(i)
		}
		return of.fields[key.text]
	case ')':
		return e.result(before, inner, in, depth)
	}
	return value{}
}

func (e *evaluator) sum(parts []span, in scope, depth int) value {
	values, isNumber, total := make([]value, len(parts)), true, 0
	for i, part := range parts {
		values[i] = e.value(part, in, depth+1)
		n, _ := strconv.Atoi(values[i].text)
		isNumber, total = isNumber && values[i].isNumber, total+n
	}
	if isNumber {
		return numberValue(total)
	}
	return e.join(values, "")
}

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

// quote returns a text as JSON, which a shell reads as that text.
func (e *evaluator) quote(v value) value {
	if !v.isText || !e.spend(len(v.text)) {
		return value{}
	}
	var out bytes.Buffer
	to := json.NewEncoder(&out)
	to.SetEscapeHTML(false)
	_ = to.Encode(v.text) // A text is always valid.
	return textValue(strings.TrimSuffix(out.String(), "\n"))
}

// result returns what a call gives back.
func (e *evaluator) result(called, args span, in scope, depth int) value {
	code := e.code[called.start:called.end]
	if onlyWord.MatchString(code) {
		return e.call(called, e.values(args, in, depth), in, depth)
	}
	m := member.FindStringSubmatchIndex(endOf(code))
	if m == nil {
		return value{}
	}
	shift := called.end - len(endOf(code))
	receiver, method := e.trim(span{called.start, shift + m[0]}), e.code[shift+m[2]:shift+m[3]]
	switch object := e.code[receiver.start:receiver.end]; {
	case object == "JSON" && method == "stringify":
		return e.quote((value{list: e.values(args, in, depth)}).at(0))
	case object == "Object":
		return entriesOf((value{list: e.values(args, in, depth)}).at(0), method)
	}
	of := e.value(receiver, in, depth+1)
	switch method {
	case "map", "flatMap":
		return e.mapped(of, e.trim(args), method == "flatMap", in, depth)
	case "entries", "values", "keys":
		return entriesOf(of, method)
	case "filter":
		return of // As if all were taken: no skill that was read may count as unused.
	case "slice":
		part := value{list: e.values(args, in, depth)}
		from, _ := strconv.Atoi(part.at(0).text)
		to, err := strconv.Atoi(part.at(1).text)
		if err != nil {
			to = len(of.list)
		}
		from = min(from, len(of.list))
		of.list = of.list[from:min(max(from, to), len(of.list))]
		return of
	case "join":
		if separator := (value{list: e.values(args, in, depth)}).at(0); of.isList && separator.isText {
			return e.join(of.list, separator.text)
		}
	case "split":
		if separator := (value{list: e.values(args, in, depth)}).at(0); of.isText && separator.text != "" {
			return listOf(strings.SplitN(of.text, separator.text, maxCommands))
		}
	case "trim":
		of.text = strings.TrimSpace(of.text)
		return of
	case "replace", "replaceAll":
		// Programs replace quotes to quote a path, and a path seldom has one.
		if strings.Contains(e.source[args.start:args.end], "'") && !strings.Contains(of.text, "'") {
			return of
		}
	}
	return value{}
}

func listOf(texts []string) value {
	list := value{isList: true}
	for _, text := range texts {
		list.list = append(list.list, textValue(text))
	}
	return list
}

func entriesOf(of value, method string) value {
	if !of.isKnown() || of.isText {
		return value{}
	}
	keys, values := of.entries()
	switch method {
	case "keys":
		return value{isList: true, list: keys}
	case "values":
		return value{isList: true, list: values}
	case "entries":
		for i := range keys {
			keys[i] = value{isList: true, list: []value{keys[i], values[i]}}
		}
		return value{isList: true, list: keys}
	}
	return value{}
}

func (e *evaluator) mapped(of value, by span, isFlat bool, in scope, depth int) value {
	list := value{isList: of.isList}
	for i, v := range of.list[:min(len(of.list), maxCommands)] {
		result := e.call(by, []value{v, numberValue(i)}, in, depth)
		if isFlat && result.isList && e.spend(32*len(result.list)) {
			list.list = append(list.list, result.list...)
		} else {
			list.list = append(list.list, result)
		}
	}
	return list
}

// call returns what a function gives back for these arguments. The function is there or has
// a name.
func (e *evaluator) call(by span, args []value, in scope, depth int) value {
	name := e.code[by.start:by.end]
	for i := range e.blocks {
		b := &e.blocks[i]
		if b.from != by.start && (b.name == "" || b.name != name) || b.isLoop && b.from == 0 {
			continue
		}
		if !e.spend(b.body.end-b.body.start) || depth > maxDepth {
			return value{}
		}
		inner, body := e.enter(b, args, in, depth), e.trim(b.body)
		if e.code[body.start:body.end] == "" {
			return value{}
		}
		if first := e.code[body.start]; first == '{' || first == ')' {
			found := givesBack.FindAllStringIndex(e.code[body.start:body.end], 2)
			if len(found) != 1 {
				break
			}
			body.start += found[0][1]
			body.end = min(body.end, endOfStatement(e.code, body.start))
		}
		if v := e.value(body, inner, depth+1); v.isKnown() {
			return v
		}
		break
	}
	first := (value{list: args}).at(0)
	switch {
	case name == "String":
		return first
	case quotes.MatchString(name), strings.Join(strings.Fields(name), "") == "JSON.stringify":
		return e.quote(first)
	}
	return value{}
}

// named returns the value of a name: that of the loop, the function or the declaration that is
// the last one around this place. A name that gets another value later is not known.
func (e *evaluator) named(name string, at int, in scope, depth int) value {
	given, isGiven := in[name]
	// The last one before this place counts. A function can also use a name that comes after it.
	var before, after []declaration
	for _, d := range e.declared[name] {
		switch {
		case at < d.since || at >= d.until || isGiven && d.pattern.start < given.from:
		case d.value.end <= at:
			before = append([]declaration{d}, before...)
		case d.pattern.start > at && !isGiven:
			after = append(after, d)
		}
	}
	found := slices.Concat(before, after)
	if len(found) == 0 {
		return given.value
	}
	if len(e.places(e.assigned, `(?:^|[;{})\n])\s*`, name, `\s*(?:[-+*/|&?]{0,2}=)[^=>]`)) > 0 {
		return value{}
	}
	d, names := found[0], scope{}
	e.bind(d.pattern, e.value(d.value, in, depth+1), names, d.value.end, depth+1)
	return names[name].value
}

func (e *evaluator) objectOf(s span, in scope, depth int) value {
	object := value{fields: map[string]value{}}
	for _, part := range e.split(s, ',') {
		part = e.trim(part)
		code := e.code[part.start:part.end]
		// The name can be quoted, and code has no quoted text.
		if name := fieldName.FindStringSubmatchIndex(e.shown[part.start:part.end]); name != nil {
			object.fields[e.shown[part.start+name[2]:part.start+name[3]]] = e.value(span{part.start + name[1], part.end}, in, depth+1)
		} else if strings.HasPrefix(code, "...") {
			maps.Copy(object.fields, e.value(span{part.start + 3, part.end}, in, depth+1).fields)
		} else if onlyWord.MatchString(code) {
			object.fields[code] = e.named(code, part.start, in, depth+1)
		}
	}
	return object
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
	parts := t.parts
	for i := t.start + 1; i < t.end-1; {
		switch rest := e.source[i : t.end-1]; {
		case rest[0] == '\\' && len(rest) > 1:
			i += 1 + max(1, unescape(&out, rest[1:]))
		case len(parts) > 0 && i == parts[0].start-len("${"):
			if text := e.value(parts[0], in, depth+1).orUnknown(); e.spend(len(text)) {
				out.WriteString(text)
			}
			i, parts = parts[0].end+1, parts[1:]
		default:
			out.WriteByte(rest[0])
			i++
		}
	}
	return textValue(out.String())
}
