package agentsetup

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// title is a heading of an instruction file.
type title struct {
	level int
	text  string
}

// titleLine is a title with its place: line is the first of its lines, and end the one after the last.
type titleLine struct {
	title
	line, end int
	// path has the titles above it and itself.
	path []title
}

type pieceKind int

const (
	// aRule is what the user wrote for an agent.
	aRule pieceKind = iota
	// aDivider is a line between two parts, and aComment one that only people read.
	aDivider
	aComment
	// anImport loads the shared file.
	anImport
	// aGreeting is the sentence at the start that Claude Code writes itself.
	aGreeting
	// aManaged is a part that another program keeps up to date.
	aManaged
)

// piece is a part of an instruction file that means something alone: one point of a list with all below it, or a
// paragraph with the list, the table or the code that it is about.
type piece struct {
	kind pieceKind
	path []title
	// line is its first line, and end the one after its last.
	line, end int
	text      string
	isPoint   bool
	// isTitle is true for a heading that is a rule. Its text is not as it is in the file.
	isTitle bool
	// same is what two pieces share that say the same.
	same string
	id   string
}

// document is an instruction file in pieces.
type document struct {
	lines  []string
	pieces []piece
	titles []titleLine
	// name is the only title of the first level, at the start of the file, or nil. It is in no path.
	name *titleLine
	// end is what ends a line in the file.
	end string
	// isOdd is true for a text that nobody can take apart without a risk: a block of code or a comment that does not
	// end, a comment in the middle of a text, or a head with settings.
	isOdd bool
}

// greeting is what `/init` of Claude Code writes, and neutral the same for all agents.
const (
	greeting = "This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository."
	neutral  = "This file provides guidance to coding agents when working with code in this repository."
)

var (
	// loadsOnly is a line that does nothing but load a file.
	loadsOnly = regexp.MustCompile(`^@\S+$`)
	// label is a line that stands above rules in the place of a heading, such as "**Never**".
	label = regexp.MustCompile(`^(\*\*[^*]+\*\*|__[^_]+__|\*[^*]+\*|_[^_]+_)[:.]?$`)
	// introduces has the words of a sentence without which a list below it could mean something else.
	introduces = regexp.MustCompile(`(?i)\b(following|below|these|this|never|always|not|no|don[’']t|avoid|forbidden|only|must|unless|when|if|before|after|except)\b`)
	tagLine    = regexp.MustCompile(`^<([A-Za-z][\w-]*)(\s[^>]*)?>$`)
	closed     = regexp.MustCompile(`^(\s*<!--.*?-->)+\s*$`)
	// marker is a comment with which a program finds its part of a file.
	marker = regexp.MustCompile(`(?i)^(.*[^a-z])?(start|begin|end)([^a-z].*)?$`)
	word   = regexp.MustCompile(`[\pL\pN]+`)
	// closing is what can stand at the end of a heading.
	closing = regexp.MustCompile(`(^|\s)#+\s*$`)
	// isRule is a title that says something to an agent, so it is no name of a file.
	isRule = regexp.MustCompile(`(?i)\b(never|always|only|must|not|no|don[’']t|avoid)\b`)
)

// boostTag is around what Laravel Boost writes, and anyGreeting the sentence at the start of many files.
const boostTag = "laravel-boost-guidelines"

var anyGreeting = regexp.MustCompile(`^This file provides (guidance|instructions|context)\b[^:]*$`)

// leastInTitle is how many words a heading with nothing below it has when it is a rule itself.
const leastInTitle = 3

// readDocument takes a text apart. where is a part of the ids of its pieces.
func readDocument(where, text string) *document {
	d := &document{end: "\n"}
	if n := strings.Count(text, "\r\n"); 2*n > strings.Count(text, "\n") {
		d.end = "\r\n"
	}
	text = plainEnds(text)
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	d.lines = strings.SplitAfter(text, "\n")
	d.lines = d.lines[:len(d.lines)-1] // What is after the last end of a line is empty.
	if len(d.lines) > 0 && strings.TrimSpace(d.lines[0]) == "---" && slices.ContainsFunc(d.lines[1:], func(l string) bool { return strings.TrimSpace(l) == "---" }) {
		d.isOdd = true
	}
	d.read()
	d.nameIt()
	d.findTitleRules()
	counts := map[string]int{}
	for i := range d.pieces {
		p := &d.pieces[i]
		if p.text == "" {
			p.text = d.rawOf(p)
		}
		p.same = sameText(p.text)
		key := strings.Join([]string{where, sectionOf(p.path), p.same}, "\x00")
		sum := sha256.Sum256([]byte(key + "\x00" + strconv.Itoa(counts[key])))
		counts[key]++
		p.id = "rule_" + hex.EncodeToString(sum[:8])
	}
	return d
}

// plainEnds is the text without the mark that some editors put before it, and with one kind of ends.
func plainEnds(text string) string {
	return strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n")
}

// rawOf is a piece as it is in the file.
func (d *document) rawOf(p *piece) string { return strings.Join(d.lines[p.line:p.end], "") }

// sameText is the text without what an editor changes. In code, each space can matter.
func sameText(text string) string {
	_, text = remarkOf(text)
	text = withoutSign(text)
	if strings.Contains(text, "```") || strings.Contains(text, "~~~") {
		return strings.TrimRight(text, " \t\n")
	}
	return strings.Join(strings.Fields(text), " ")
}

// remarkOf takes the remarks above a rule from its text.
func remarkOf(text string) (remark, rule string) {
	rule = text
	for strings.HasPrefix(strings.TrimSpace(rule), "<!--") {
		_, rest, isClosed := strings.Cut(rule, "-->")
		if !isClosed || strings.TrimSpace(rest) == "" {
			break
		}
		rule = strings.TrimLeft(rest, "\n")
	}
	return text[:len(text)-len(rule)], rule
}

// findTitleRules makes a rule of each heading that says something and has nothing below it.
func (d *document) findTitleRules() {
	for i := range d.titles {
		one := &d.titles[i]
		if d.name != nil && i == 0 || len(strings.Fields(one.text)) < leastInTitle || strings.EqualFold(one.text, forAll) || slices.ContainsFunc(ownHeadings, one.is) {
			continue
		}
		if i+1 < len(d.titles) && d.titles[i+1].level > one.level ||
			slices.ContainsFunc(d.pieces, func(p piece) bool { return p.kind != aDivider && d.isBelow(&p, i) }) { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
			continue
		}
		d.pieces = append(d.pieces, piece{path: one.path[:len(one.path)-1], line: one.line, end: one.end, text: "- " + one.text + "\n", isPoint: true, isTitle: true})
	}
	slices.SortStableFunc(d.pieces, func(a, b piece) int { return a.line - b.line }) //nolint:gocritic // hugeParam: slices.SortStableFunc takes it by value.
}

func (t *title) is(heading string) bool { return strings.EqualFold(t.text, heading) }

// scan says which lines are in a block of code or in a comment.
func (d *document) scan() (hidden, isComment []bool) {
	hidden, isComment = make([]bool, len(d.lines)), make([]bool, len(d.lines))
	open := ""
	for i := 0; i < len(d.lines); i++ {
		line := d.lines[i]
		m := fence.FindStringSubmatch(line)
		if open != "" {
			hidden[i] = true
			if len(m) > 0 && strings.HasPrefix(m[1], open) && strings.TrimSpace(m[2]) == "" {
				open = ""
			}
			continue
		}
		if m != nil {
			hidden[i], open = true, m[1]
			continue
		}
		text := inCode.ReplaceAllString(line, "")
		at := strings.LastIndex(text, "<!--")
		if at < 0 {
			continue
		}
		if strings.Contains(text[at:], "-->") {
			hidden[i] = closed.MatchString(line) // Else it is a remark in a rule.
			isComment[i] = hidden[i]
			continue
		}
		end := i + 1
		for end < len(d.lines) && !strings.Contains(d.lines[end], "-->") {
			end++
		}
		if end == len(d.lines) || !strings.HasPrefix(strings.TrimSpace(line), "<!--") || !strings.HasSuffix(strings.TrimSpace(d.lines[end]), "-->") {
			d.isOdd = true
			continue
		}
		for ; i < end; i++ {
			hidden[i], isComment[i] = true, true
		}
		hidden[end], isComment[end] = true, true
	}
	d.isOdd = d.isOdd || open != ""
	return hidden, isComment
}

func withoutSign(text string) string {
	if m := pointLine.FindStringSubmatch(text); m != nil {
		return text[len(m[1])+len(m[2]):]
	}
	return text
}

// sectionOf names the place of a piece, for people and to compare it.
func sectionOf(path []title) string {
	names := make([]string, len(path))
	for i, one := range path {
		names[i] = one.text
	}
	return strings.Join(names, " / ")
}

func (d *document) read() {
	hidden, isComment := d.scan()
	var path []title
	isBlank := func(i int) bool { return strings.TrimSpace(d.lines[i]) == "" }
	// What the last piece takes in: all until the next heading, a list and code, also a text, or more points.
	var takesAll, takesList, takesText, inList bool
	forget := func() { takesAll, takesList, takesText, inList = false, false, false, false }
	above := -1 // The first line of a comment right above the next piece.
	add := func(p *piece) {
		forget()
		p.path = path
		if above >= 0 {
			p.line, above = above, -1
		}
		d.pieces = append(d.pieces, *p)
	}
	last := func() *piece {
		if len(d.pieces) == 0 || len(d.titles) > 0 && d.titles[len(d.titles)-1].line > d.pieces[len(d.pieces)-1].line {
			return nil // A heading is between them.
		}
		if p := &d.pieces[len(d.pieces)-1]; p.kind == aRule {
			return p
		}
		return nil
	}
	// put makes a new piece, or a part of the last one.
	put := func(p *piece, isPart bool) {
		if before := last(); before != nil && isPart {
			before.end, above = p.end, -1
			return
		}
		add(p)
	}
	for i := 0; i < len(d.lines); {
		if isBlank(i) {
			i++
			continue
		}
		line := strings.TrimSpace(d.lines[i])
		if isComment[i] {
			end := i + 1
			for end < len(d.lines) && isComment[end] && !strings.Contains(d.lines[end-1], "-->") {
				end++
			}
			isAlone := bigMarker.MatchString(d.lines[i]) || slices.ContainsFunc(d.lines[i+1:end], pointLine.MatchString)
			if to := managedEnd(d.lines, isComment, i); to > 0 {
				add(&piece{kind: aManaged, line: i, end: to})
				i = to
				continue
			}
			next := end
			for next < len(d.lines) && isComment[next] && managedEnd(d.lines, isComment, next) == 0 {
				next++
			}
			level := 0
			if next < len(d.lines) {
				level, _ = headingAt(d.lines, next)
			}
			if next < len(d.lines) && !isAlone && !isBlank(next) && !isComment[next] && level == 0 && !divider.MatchString(strings.TrimSpace(d.lines[next])) {
				if above < 0 {
					above = i // It is about what stands right below it.
				}
			} else {
				add(&piece{kind: aComment, line: i, end: end})
			}
			i = end
			continue
		}
		if hidden[i] { // A block of code, which is nothing without the text above it.
			end := i + 1
			for end < len(d.lines) && hidden[end] && !isComment[end] && !closesCode(d.lines, i, end-1) {
				end++
			}
			put(&piece{line: i, end: end}, true)
			takesText = false
			i = end
			continue
		}
		if m := tagLine.FindStringSubmatch(line); m != nil {
			if to := slices.IndexFunc(d.lines[i:], func(l string) bool { return strings.TrimSpace(l) == "</"+m[1]+">" }); to > 0 && m[1] == boostTag {
				add(&piece{kind: aManaged, line: i, end: i + to + 1})
				i += to + 1
				continue
			} else if to > 0 {
				put(&piece{line: i, end: i + to + 1}, takesAll || takesText)
				takesText = false
				i += to + 1
				continue
			}
		}
		loads := loadsOnly.MatchString(line)
		if level, text := headingAt(d.lines, i); level > 0 && !loads {
			end := i + 1
			if !strings.HasPrefix(line, "#") {
				end++
			}
			path = slices.Clone(path)
			path = slices.DeleteFunc(path, func(t title) bool { return t.level >= level })
			path = append(path, title{level, strings.TrimSpace(closing.ReplaceAllString(text, ""))})
			d.titles = append(d.titles, titleLine{title: path[len(path)-1], line: i, end: end, path: path})
			forget()
			i = end
			continue
		}
		if divider.MatchString(line) {
			add(&piece{kind: aDivider, line: i, end: i + 1})
			i++
			continue
		}
		m := pointLine.FindStringSubmatch(d.lines[i])
		if widthOf(indentOf(d.lines[i])) >= codeWidth && (i == 0 || isBlank(i-1) || m != nil) { // Code without a sign above it.
			end := i + 1
			for end < len(d.lines) && !hidden[end] && (isBlank(end) || widthOf(indentOf(d.lines[end])) >= codeWidth) {
				end++
			}
			for isBlank(end - 1) {
				end--
			}
			put(&piece{line: i, end: end}, true)
			takesText = false
			i = end
			continue
		}
		if m != nil {
			end := min(pointEnd(d.lines, i, widthOf(m[1])), len(d.lines))
			for end > i+1 && isBlank(end-1) {
				end--
			}
			isStep := m[2][0] >= '0' && m[2][0] <= '9'
			before := last()
			isNext := before != nil && isStep && before.isPoint && inList
			if before != nil && (takesAll || takesList || inList && !before.isPoint || isNext) { // A step of a procedure means nothing alone.
				inList, takesList, takesText = true, false, false
				before.end, above = end, -1
			} else {
				add(&piece{line: i, end: end, isPoint: true})
				inList = isStep
			}
			i = end
			continue
		}
		end := i + 1
		for !loads && end < len(d.lines) && !isBlank(end) && !hidden[end] && !pointLine.MatchString(d.lines[end]) && !divider.MatchString(strings.TrimSpace(d.lines[end])) &&
			!loadsOnly.MatchString(strings.TrimSpace(d.lines[end])) && !tagLine.MatchString(strings.TrimSpace(d.lines[end])) {
			if level, _ := headingAt(d.lines, end); level > 0 {
				break
			}
			end++
		}
		isLabel := end == i+1 && label.MatchString(line)
		put(&piece{line: i, end: end}, takesAll && !isLabel || takesText || takesList && strings.ContainsAny(line[:1], "|>"))
		text := strings.TrimRight(strings.TrimSpace(strings.Join(d.lines[i:end], "")), "*_")
		takesText = strings.HasSuffix(text, ":")
		takesList = takesText || !loads && !anyGreeting.MatchString(text) &&
			(!strings.HasSuffix(text, ".") && !strings.HasSuffix(text, "!") && !strings.HasSuffix(text, "?") || introduces.MatchString(text) || namesClaude.MatchString(text) || namesOther.MatchString(text))
		takesAll, inList = takesAll || isLabel, false
		i = end
	}
}

// codeWidth is how far a line without a list above it is indented when it is code.
const codeWidth = 4

// closesCode reports whether the line at end closes the block of code that starts at start.
func closesCode(lines []string, start, end int) bool {
	open, closing := fence.FindStringSubmatch(lines[start]), fence.FindStringSubmatch(lines[end])
	return end > start && open != nil && closing != nil && strings.HasPrefix(closing[1], open[1]) && strings.TrimSpace(closing[2]) == ""
}

// managedEnd returns the line after a part between two comments with a start and an end of the same name, or 0.
func managedEnd(lines []string, isComment []bool, start int) int {
	kind, name := markerOf(lines[start])
	if kind != "start" && kind != "begin" || strings.Contains(strings.ToLower(lines[start]), "manual") {
		return 0 // Between "MANUAL ADDITIONS" are the rules of the user.
	}
	for i := start + 1; i < len(lines); i++ {
		if isComment[i] {
			if kind, other := markerOf(lines[i]); kind == "end" && other == name {
				return i + 1
			}
		}
	}
	return 0
}

// bigMarker is one that has to stay where it is, also when nobody finds its other end.
var bigMarker = regexp.MustCompile(`\b(START|BEGIN|END)\b`)

// markerOf returns the kind of a marker, and the first word beside it.
func markerOf(line string) (kind, name string) {
	inner := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "<!--"), "-->")
	m := marker.FindStringSubmatch(inner)
	if m == nil {
		return "", ""
	}
	return strings.ToLower(m[2]), strings.ToLower(word.FindString(m[1] + " " + m[3]))
}

// nameIt finds the name of the file and what is no rule, and takes the name out of the paths.
func (d *document) nameIt() {
	tops := 0
	for _, one := range d.titles {
		if one.level == 1 {
			tops++
		}
	}
	if tops == 1 && d.titles[0].level == 1 && !isRule.MatchString(d.titles[0].text) && !slices.ContainsFunc(d.pieces, func(p piece) bool { return p.line < d.titles[0].line && p.kind == aRule }) { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
		d.name = &d.titles[0]
		without := func(path []title) []title {
			return slices.DeleteFunc(slices.Clone(path), func(t title) bool { return t.level == 1 })
		}
		for i := range d.titles[1:] {
			d.titles[i+1].path = without(d.titles[i+1].path)
		}
		for i := range d.pieces {
			d.pieces[i].path = without(d.pieces[i].path)
		}
	}
	for i := range d.pieces {
		p := &d.pieces[i]
		if text := strings.Join(strings.Fields(strings.Join(d.lines[p.line:p.end], "")), " "); text == greeting || text == neutral {
			p.kind = aGreeting
		}
	}
}

// listEnd stands between a list and what would become a part of it without what was between them. It is no comment,
// because Claude Code takes those out before it reads a file.
const listEnd = "---"

// joins reports whether a text would become a part of the one above it, or change what that says.
func joins(above, text string) bool {
	return !slices.Equal(rulesIn(above+"\n"+text), append(rulesIn(above), rulesIn(text)...))
}

// rulesIn has the text of each rule.
func rulesIn(text string) (rules []string) { return readDocument("", text).rulesAfter(nil, nil) }

func (d *document) rulesAfter(gone map[int]bool, instead map[int]string) (rules []string) {
	for i := range d.pieces {
		switch p := &d.pieces[i]; {
		case p.kind != aRule && p.kind != anImport:
		case instead[i] != "":
			rules = append(rules, rulesIn(instead[i])...)
		case !gone[i]:
			rules = append(rules, p.same)
		}
	}
	return rules
}

// text is the file without the pieces that are in gone, and with others in the place of some. A heading that has
// nothing below it any more goes too.
func (d *document) text(gone map[int]bool, instead map[int]string, withoutName bool) string {
	drop := make([]bool, len(d.lines))
	at := map[int]string{}
	ends := map[int]bool{}
	textOf := func(i int) string { return cmp.Or(instead[i], d.rawOf(&d.pieces[i])) }
	before, isNew := -1, false
	for i := range d.pieces {
		p := &d.pieces[i]
		isNew = isNew || gone[i] || instead[i] != ""
		if gone[i] && instead[i] == "" || p.kind == aComment {
			continue
		}
		if before >= 0 && isNew && p.kind != aManaged && samePath(d.pieces[before].path, p.path) && joins(textOf(before), textOf(i)) {
			ends[p.line] = true
		}
		before, isNew = i, instead[i] != ""
	}
	for i := range d.pieces {
		if p := &d.pieces[i]; gone[i] || instead[i] != "" {
			for n := p.line; n < p.end; n++ {
				drop[n] = true
			}
			at[p.line] = instead[i]
		}
	}
	for i := range d.titles {
		one := &d.titles[i]
		isName := d.name != nil && i == 0
		lost, has := false, false
		for j := range d.pieces {
			if d.isBelow(&d.pieces[j], i) {
				lost, has = lost || gone[j], has || !gone[j] && d.pieces[j].kind != aDivider
			}
		}
		if isName && withoutName || !isName && lost && !has {
			for n := one.line; n < one.end; n++ {
				drop[n] = true
			}
		}
	}
	var out strings.Builder
	// After something went, two empty lines are one.
	cut, blank := false, true
	for i, line := range d.lines {
		if ends[i] {
			if !blank {
				out.WriteString("\n")
			}
			out.WriteString(listEnd + "\n\n")
			blank, cut = true, false
		}
		if text := at[i]; text != "" {
			if !blank && !pointLine.MatchString(text) {
				out.WriteString("\n")
			}
			out.WriteString(text)
			blank, cut = false, false
		}
		isBlank := strings.TrimSpace(line) == ""
		switch {
		case drop[i]:
			cut = true
			continue
		case isBlank && cut && blank:
			continue
		case !isBlank:
			// Without what was between them, two texts would be one, and one above a divider a heading.
			if cut && !blank && !heading.MatchString(line) && !pointLine.MatchString(line) {
				out.WriteString("\n")
			}
			cut = false
		}
		out.WriteString(line)
		blank = isBlank
	}
	if cut {
		return strings.TrimRight(out.String(), "\n") + "\n"
	}
	return out.String()
}

// isBelow reports whether a piece is in the part of the title with this number.
func (d *document) isBelow(p *piece, n int) bool {
	if p.line < d.titles[n].line {
		return false
	}
	for _, next := range d.titles[n+1:] {
		if next.level <= d.titles[n].level {
			return p.line < next.line
		}
	}
	return true
}

// partEnd returns the line after the last one of the pieces right below the title, and after all that is below it when
// whole is true. n is -1 for what is above the first title.
func (d *document) partEnd(n int, whole bool) int {
	from, to := 0, len(d.lines)
	if d.name != nil {
		from = d.name.end
	}
	next := 0
	if n >= 0 {
		from, next = d.titles[n].end, n+1
	} else if d.name != nil {
		next = 1
	}
	for ; next < len(d.titles); next++ {
		if !whole || n >= 0 && d.titles[next].level <= d.titles[n].level {
			to = d.titles[next].line
			break
		}
	}
	for to > from && strings.TrimSpace(d.lines[to-1]) == "" {
		to--
	}
	return to
}
