package agentsetup

import (
	"crypto/sha256"
	"encoding/hex"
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
}

// greeting is what `/init` of Claude Code writes, and neutral the same for all agents.
const (
	greeting = "This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository."
	neutral  = "This file provides guidance to coding agents when working with code in this repository."
)

// readDocument takes a text apart. where is a part of the ids of its pieces.
func readDocument(where, text string) *document {
	d := &document{end: "\n"}
	if strings.Contains(text, "\r\n") {
		d.end = "\r\n"
		text = strings.ReplaceAll(text, "\r\n", "\n")
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	d.lines = strings.SplitAfter(text, "\n")
	d.lines = d.lines[:len(d.lines)-1] // What is after the last end of a line is empty.
	d.read()
	d.nameIt()
	counts := map[string]int{}
	for i := range d.pieces {
		p := &d.pieces[i]
		p.text = strings.Join(d.lines[p.line:p.end], "")
		p.same = sameWords(withoutSign(p.text))
		key := strings.Join([]string{where, sectionOf(p.path), p.same}, "\x00")
		sum := sha256.Sum256([]byte(key + "\x00" + strconv.Itoa(counts[key])))
		counts[key]++
		p.id = "rule_" + hex.EncodeToString(sum[:8])
	}
	return d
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
	hidden, isComment := hiddenBy(d.lines)
	var path []title
	isBlank := func(i int) bool { return strings.TrimSpace(d.lines[i]) == "" }
	// asks is true after a text such as "Run these:", to which the next list, table or code belongs.
	asks, inAsked := false, false
	add := func(p *piece) {
		p.path = path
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
			kind := aComment
			if to := managedEnd(d.lines, isComment, i); to > 0 {
				kind, end = aManaged, to
			}
			add(&piece{kind: kind, line: i, end: end})
			i, asks, inAsked = end, false, false
			continue
		}
		if hidden[i] { // A block of code, which is nothing without the text above it.
			end := i + 1
			for end < len(d.lines) && hidden[end] && !isComment[end] && !closesCode(d.lines, i, end-1) {
				end++
			}
			if before := last(); before != nil {
				before.end = end
			} else {
				add(&piece{line: i, end: end})
			}
			i, asks = end, false
			continue
		}
		if level, text := headingAt(d.lines, i); level > 0 {
			end := i + 1
			if !strings.HasPrefix(line, "#") {
				end++
			}
			path = slices.Clone(path)
			path = slices.DeleteFunc(path, func(t title) bool { return t.level >= level })
			path = append(path, title{level, strings.TrimSpace(strings.TrimRight(text, "#"))})
			d.titles = append(d.titles, titleLine{title: path[len(path)-1], line: i, end: end, path: path})
			i, asks, inAsked = end, false, false
			continue
		}
		if divider.MatchString(line) {
			add(&piece{kind: aDivider, line: i, end: i + 1})
			i, asks, inAsked = i+1, false, false
			continue
		}
		if m := pointLine.FindStringSubmatch(d.lines[i]); m != nil {
			end := min(pointEnd(d.lines, i, widthOf(m[1])), len(d.lines))
			for end > i+1 && isBlank(end-1) {
				end--
			}
			before := last()
			isStep := m[2][0] >= '0' && m[2][0] <= '9'
			isNext := before != nil && isStep && before.isPoint && !strings.ContainsAny(strings.TrimSpace(d.lines[before.line])[:1], "-*+")
			if before != nil && (asks || inAsked || isNext) { // A step of a procedure means nothing alone.
				inAsked = inAsked || asks
				before.end = end
			} else {
				add(&piece{line: i, end: end, isPoint: true})
			}
			i, asks = end, false
			continue
		}
		end := i + 1
		for end < len(d.lines) && !isBlank(end) && !hidden[end] && !pointLine.MatchString(d.lines[end]) && !divider.MatchString(strings.TrimSpace(d.lines[end])) {
			if level, _ := headingAt(d.lines, end); level > 0 {
				break
			}
			end++
		}
		if before := last(); before != nil && asks && strings.HasPrefix(line, "|") {
			before.end = end
		} else {
			add(&piece{line: i, end: end})
		}
		i, asks, inAsked = end, strings.HasSuffix(strings.TrimRight(strings.TrimSpace(d.lines[end-1]), "*_"), ":"), false
	}
}

// closesCode reports whether the line at end closes the block of code that starts at start.
func closesCode(lines []string, start, end int) bool {
	open, closing := fence.FindStringSubmatch(lines[start]), fence.FindStringSubmatch(lines[end])
	return end > start && open != nil && closing != nil && strings.HasPrefix(closing[1], open[1]) && strings.TrimSpace(closing[2]) == ""
}

// managedEnd returns the line after a part between two comments with a start and an end, or 0.
func managedEnd(lines []string, isComment []bool, start int) int {
	upper := strings.ToUpper(lines[start])
	if !strings.Contains(upper, "START") && !strings.Contains(upper, "BEGIN") {
		return 0
	}
	for i := start + 1; i < len(lines); i++ {
		if isComment[i] && strings.Contains(strings.ToUpper(lines[i]), "END") {
			return i + 1
		}
	}
	return 0
}

// nameIt finds the name of the file and what is no rule, and takes the name out of the paths.
func (d *document) nameIt() {
	tops := 0
	for _, one := range d.titles {
		if one.level == 1 {
			tops++
		}
	}
	if tops == 1 && d.titles[0].level == 1 && !slices.ContainsFunc(d.pieces, func(p piece) bool { return p.line < d.titles[0].line && p.kind == aRule }) { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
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

// text is the file without the pieces that are in gone, and with others in the place of some. A heading that has
// nothing below it any more goes too.
func (d *document) text(gone map[int]bool, instead map[int]string, withoutName bool) string {
	drop := make([]bool, len(d.lines))
	at := map[int]string{}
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
			if level, _ := headingAt(d.lines, i); cut && !blank && level == 0 && !pointLine.MatchString(line) {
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
