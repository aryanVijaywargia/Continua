package agentsetup

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Pick is whose words stay of two rules about the same thing.
type Pick string

// The picks.
const (
	PickClaude Pick = "claude"
	PickShared Pick = "shared"
	PickBoth   Pick = "both"
)

// Choices are what the user decided about the rules. What is not in them stays as Continua suggests.
type Choices struct {
	// Places are by the id of the rule, and Picks by that of the pair.
	Places map[string]Place
	Picks  map[string]Pick
}

// ErrCantShare reports files that Continua does not change, see Instructions.Trouble.
var ErrCantShare = errors.New("continua does not change these files")

// SharePlan is what the files become.
type SharePlan struct {
	// Files are only those that change.
	Files []Replacement
	// Open are the ids of the pairs without a pick, and those of the rules in doubt without a place. A rule in a
	// pair needs a place only when both sides stay. Both sides of such a pair are in the files.
	Open []string
	// Against are two rules each that contradict each other and that both stay: one that the user picked, and one that
	// says the same as what they left out.
	Against []RulesAgainst
	// Alike are pairs with a rule of a contradiction and one that stays and has nearly the same words, so that it may not
	// fit any more. Nobody compared the two.
	Alike []AlikeRules
	// Repeated are the ids of rules that stay beside one that the user picked, and say the same. Only one pair of a rule
	// is a choice.
	Repeated []string
	// Twice is how many parts Claude Code gets two times, see Instructions.Twice.
	Twice int
	// All, Claude and Others are how many rules have each place, and Moved how many reach an agent that did not get them.
	All, Claude, Others, Moved int
	// TooLong is true when Codex would not read all of AGENTS.md.
	TooLong bool
	// Token is another one when the files or the plan changed.
	Token string
}

// RulesAgainst are the ids of two rules that nobody can follow both.
type RulesAgainst struct{ Picked, Other string }

// Plan says what the files become with these choices, and changes nothing.
func (in *Instructions) Plan(places *Places, agents []agentlog.Agent, choices *Choices) (*SharePlan, error) {
	if in.State == SharedByTool || in.State == SharedGone || in.Trouble != "" || in.claudeDoc == nil || in.claude == nil && in.shared == nil || in.State == SharedAlready && !in.hasImport {
		return nil, ErrCantShare
	}
	plan := &SharePlan{Twice: in.Twice()}
	goneClaude, goneShared, instead := map[int]bool{}, map[int]bool{}, map[int]string{}
	var add, others, stay []*piece
	paired, isWaiting, isLeftOut := map[string]bool{}, map[string]bool{}, map[string]bool{}
	mark := func(marks map[string]bool, sides ...[]string) {
		for _, id := range slices.Concat(sides...) {
			marks[id] = true
		}
	}
	for i := range in.Pairs {
		pair := &in.Pairs[i]
		pick := choices.Picks[pair.ID()]
		switch pick {
		case PickClaude, PickShared:
			mark(paired, pair.Claude, pair.Shared)
			stays, goes := pair.Shared, pair.Claude
			if pick == PickClaude {
				stays, goes = goes, stays
				add = append(add, in.takeClaude(pair, goneShared, instead)...)
			}
			mark(isLeftOut, goes)
			for _, id := range pair.Claude {
				goneClaude[in.Rules[in.at(id)].inClaude] = true
			}
			plan.All += len(stays)
			plan.Moved += len(stays)
		case PickBoth:
		default:
			plan.Open = append(plan.Open, pair.ID())
			mark(isWaiting, pair.Claude, pair.Shared)
		}
	}
	plan.Against = in.stillAgainst(isLeftOut)
	plan.Repeated = in.repeated(isLeftOut, isWaiting, paired)
	for _, two := range in.alike {
		if !isWaiting[two.Compared] {
			plan.Alike = append(plan.Alike, two)
		}
	}
	for i := range in.Rules {
		rule := &in.Rules[i]
		if paired[rule.ID] {
			continue
		}
		place := rule.Place
		if chosen := choices.Places[rule.ID]; !rule.IsFixed && (chosen == PlaceAll || chosen == PlaceClaude && !rule.InShared || chosen == PlaceOthers && !rule.InClaude) {
			place = chosen
		} else if rule.InDoubt && !isWaiting[rule.ID] { // First comes the choice between the two rules.
			plan.Open = append(plan.Open, rule.ID)
		}
		switch place {
		case PlaceClaude:
			plan.Claude++
			if in.hasImport && rule.mayBeForAll() { // Below its heading, nobody takes it for a new one again.
				stay = append(stay, &in.claudeDoc.pieces[rule.inClaude])
				goneClaude[rule.inClaude] = true
			}
		case PlaceOthers:
			plan.Others++
			if !rule.IsFixed {
				others = append(others, &in.sharedDoc.pieces[rule.inShared])
				goneShared[rule.inShared] = true
			}
		default:
			plan.All++
			if !rule.InShared || !rule.InClaude {
				plan.Moved++
			}
			if rule.inClaude >= 0 {
				goneClaude[rule.inClaude] = true
				mine := &in.claudeDoc.pieces[rule.inClaude]
				if rule.inShared < 0 {
					add = append(add, mine)
				} else if remark, _ := remarkOf(mine.text); remark != "" && !in.claudeSecrets[rule.inClaude] {
					if other := in.sharedDoc.pieces[rule.inShared].text; !strings.Contains(other, strings.TrimSpace(remark)) {
						instead[rule.inShared] = remark + other
					}
				}
			}
		}
	}
	if in.shared == nil && plan.All == 0 {
		return plan, nil // Nothing would be in the shared file.
	}
	keep := map[int]bool{} // For a new shared file, what stays out of it.
	for i := range in.claudeDoc.pieces {
		switch in.claudeDoc.pieces[i].kind {
		case aRule, aManaged:
			keep[i] = !goneClaude[i]
		case anImport:
			keep[i] = true
			goneClaude[i] = goneClaude[i] || !in.hasImport
		case aComment:
			// Claude Code never reads a comment, and another agent could take a rule in it for one.
			keep[i] = in.claudeSecrets[i] || slices.ContainsFunc(strings.Split(in.claudeDoc.pieces[i].text, "\n"), pointLine.MatchString)
			goneClaude[i] = goneClaude[i] || in.shared == nil && !keep[i]
		default: // They were about the whole file.
			goneClaude[i] = goneClaude[i] || !in.hasImport
		}
	}
	for i := range in.sharedDoc.pieces {
		if in.sharedDoc.pieces[i].kind == anImport { // It sends the reader to a file that has only the import now.
			goneShared[i] = true
		}
	}
	claude, shared := in.claudeAfter(goneClaude), ""
	if len(stay) > 0 {
		claude = in.importLast(in.under(claude, OnlyClaude, stay))
	}
	if in.shared == nil {
		// Nearly all of the file is for all agents, so it keeps its form.
		shared = in.claudeDoc.text(keep, nil, false)
		if name := in.claudeDoc.name; name != nil && strings.EqualFold(name.text, claudeName) {
			shared = strings.Replace(shared, name.text, sharedName, 1)
		}
		shared = strings.TrimLeft(strings.Replace(shared, greeting, neutral, 1), "\n")
		d := readDocument("", shared)
		for i := range d.titles {
			if one := &d.titles[i]; one.is(OnlyClaude) { // The user decided something else.
				d.lines[one.line] = strings.Replace(d.lines[one.line], one.text, forAll, 1)
			}
		}
		shared = strings.Join(d.lines, "")
	} else {
		shared = in.sharedAfter(goneShared, instead, add, others)
	}
	if !in.hasAll(claude, shared, goneClaude, goneShared, instead, stay, add, others, keep) || countSecrets(shared) > countSecrets(valueOf(in.shared)) {
		return nil, ErrCantShare
	}
	ends := in.sharedDoc
	if in.shared == nil {
		ends = in.claudeDoc
	}
	in.addFile(plan, in.SharedFile, in.shared, withEnds(shared, ends.end))
	in.addFile(plan, in.ClaudeFile, in.claude, withEnds(claude, in.claudeDoc.end))
	if slices.Contains(agents, agentlog.Codex) {
		plan.TooLong = len(shared) > codexLimit(places, in.project)
	}
	sum := sha256.New()
	for i := range plan.Files {
		file := &plan.Files[i]
		sum.Write([]byte(file.File + "\x00" + valueOf(file.Before) + "\x00" + valueOf(file.After) + "\x00"))
	}
	plan.Token = hex.EncodeToString(sum.Sum(nil)[:12])
	return plan, nil
}

// takeClaude puts the rules of CLAUDE.md into the place of those of the shared file, and returns those that have no place
// there. Below another heading, a rule would say something else.
func (in *Instructions) takeClaude(pair *RuleSides, goneShared map[int]bool, instead map[int]string) (add []*piece) {
	left := map[int]bool{}
	for _, id := range pair.Shared {
		left[in.Rules[in.at(id)].inShared] = true
	}
	for _, id := range pair.Claude {
		mine, at := &in.claudeDoc.pieces[in.Rules[in.at(id)].inClaude], -1
		for i := range in.sharedDoc.pieces {
			if at < 0 && left[i] && samePath(mine.path, in.sharedDoc.pieces[i].path) {
				at = i
			}
		}
		if at < 0 {
			add = append(add, mine)
			continue
		}
		instead[at] = mine.text
		delete(left, at)
	}
	for at := range left {
		goneShared[at] = true
	}
	return add
}

// stillAgainst finds what contradicts a rule that the user picked, and stays: one of the same file that says the same as
// the rule that they left out. When each of those two says something more, nobody knows if it contradicts too.
func (in *Instructions) stillAgainst(isLeftOut map[string]bool) (all []RulesAgainst) {
	for _, pair := range in.Found {
		if pair.Kind != PairAgainst || isLeftOut[pair.Claude] == isLeftOut[pair.Shared] {
			continue
		}
		for _, same := range in.Found {
			one := RulesAgainst{pair.Claude, same.Claude}
			if isLeftOut[pair.Claude] {
				one = RulesAgainst{pair.Shared, same.Shared}
			}
			isSame := same.Claude == pair.Claude || same.Shared == pair.Shared
			if same.Kind == PairSame && same.More != PickBoth && isSame && one.Picked != one.Other && !isLeftOut[one.Other] && !slices.Contains(all, one) {
				all = append(all, one)
			}
		}
	}
	return all
}

// repeated finds the rules that stay and say the same as one that the user picked, and nothing more. When they keep both
// rules of a pair, or have not picked yet, that is no surprise.
func (in *Instructions) repeated(isLeftOut, isWaiting, isPicked map[string]bool) (all []string) {
	goes := func(id string) bool { return isLeftOut[id] || isWaiting[id] }
	for _, pair := range in.Found {
		other, more := pair.Shared, PickShared
		if isPicked[other] && !isPicked[pair.Claude] {
			other, more = pair.Claude, PickClaude
		}
		if pair.Kind != PairSame || pair.More == PickBoth || pair.More == more || goes(pair.Claude) || goes(pair.Shared) {
			continue
		}
		if (isPicked[pair.Claude] || isPicked[pair.Shared]) && !slices.Contains(all, other) {
			all = append(all, other)
		}
	}
	return all
}

// hasAll checks the new files against the old ones: each rule is there, alone or with what it belongs to.
func (in *Instructions) hasAll(claude, shared string, goneClaude, goneShared map[int]bool, instead map[int]string, stay, add, others []*piece, keep map[int]bool) bool {
	without := func(all []string) []string {
		all = slices.DeleteFunc(all, func(rule string) bool { return loadsOnly.MatchString(rule) && in.loadsShared(rule) })
		slices.Sort(all)
		return all
	}
	more := func(all []string, pieces ...*piece) []string {
		for _, p := range pieces {
			all = append(all, p.same)
		}
		return all
	}
	wantShared := in.claudeDoc.rulesAfter(keep, nil)
	if in.shared != nil {
		wantShared = more(more(in.sharedDoc.rulesAfter(goneShared, instead), add...), others...)
	}
	return slices.Equal(without(rulesIn(claude)), without(more(in.claudeDoc.rulesAfter(goneClaude, nil), stay...))) &&
		slices.Equal(without(rulesIn(shared)), without(wantShared))
}

func (in *Instructions) addFile(plan *SharePlan, file string, before *string, after string) {
	if before != nil && withoutEnd(plainEnds(*before)) == withoutEnd(plainEnds(after)) || before == nil && strings.TrimSpace(after) == "" {
		return
	}
	change := Replacement{File: file, Project: in.project, Before: before, After: &after}
	if before == nil { // Who can read the rules stays the same.
		change.Like = in.ClaudeFile
		if file == in.ClaudeFile {
			change.Like = in.SharedFile
		}
	}
	plan.Files = append(plan.Files, change)
}

// withoutEnd leaves out what the last line of a file ends with.
func withoutEnd(text string) string { return strings.TrimRight(text, "\r\n") }

func withEnds(text, end string) string {
	if end == "\n" {
		return text
	}
	return strings.ReplaceAll(text, "\n", end)
}

func codexLimit(places *Places, project string) int {
	limit := codexReads
	for _, folder := range []string{places.CodexFolder, filepath.Join(project, ".codex")} {
		if folder != "" {
			if set := codexConfigAt(filepath.Join(folder, "config.toml")).MaxBytes; set > 0 {
				limit = set
			}
		}
	}
	return limit
}

// claudeAfter is the CLAUDE.md that loads the shared file, with what only Claude Code follows below it.
func (in *Instructions) claudeAfter(gone map[int]bool) string {
	d := in.claudeDoc
	if in.hasImport {
		return d.text(gone, nil, false)
	}
	text := in.importLine() + "\n"
	keepsName := in.hasOwnName && len(d.rulesAfter(gone, nil)) > 0
	if left := strings.Trim(d.text(gone, nil, !keepsName), "\n"); left != "" {
		text = in.importLast(text + "\n## " + OnlyClaude + "\n\n" + below(left, 3) + "\n")
	}
	return text
}

// importLine is what loads the shared file.
func (in *Instructions) importLine() string {
	path, err := filepath.Rel(filepath.Dir(in.ClaudeFile), in.SharedFile)
	if err != nil {
		path = sharedName
	}
	return "@" + filepath.ToSlash(path)
}

// importLast puts the import to the end, below a heading of its own. People and agents add a new rule at the end of a
// file, and there it would be one that is only for Claude Code.
func (in *Instructions) importLast(text string) string {
	line := in.importLine()
	find := func(d *document) int {
		return slices.IndexFunc(d.pieces, func(p piece) bool { return p.kind == aRule && strings.TrimSpace(p.text) == line }) //nolint:gocritic // hugeParam: slices.IndexFunc takes it by value.
	}
	d := readDocument("", text)
	at := find(d)
	if at < 0 {
		return text
	}
	last := strings.Trim(d.text(map[int]bool{at: true}, nil, false), "\n") + "\n\n## " + forAll + "\n\n" + line + "\n"
	if find(readDocument("", last)) < 0 {
		return text // Such as after a comment that does not end.
	}
	return last
}

// below makes the headings of a text smaller, so that all of it is below one of the level before.
func below(text string, level int) string {
	d := readDocument("", text)
	least := 7
	if n := len(d.titles); n > 0 && "## "+d.titles[n-1].text == AdviceHeading {
		d.titles = d.titles[:n-1] // Continua finds this one again by its form.
	}
	for i := range d.titles {
		least = min(least, d.titles[i].level)
	}
	if least >= level || len(d.titles) == 0 {
		return strings.TrimRight(strings.Join(d.lines, ""), "\n")
	}
	for i := range d.titles {
		one := &d.titles[i]
		d.lines[one.line] = strings.Repeat("#", min(one.level+level-least, 6)) + " " + one.text + "\n"
		for n := one.line + 1; n < one.end; n++ {
			d.lines[n] = ""
		}
	}
	return strings.TrimRight(strings.Join(d.lines, ""), "\n")
}

// sharedAfter is the AGENTS.md with the new rules, each below the heading that it had.
func (in *Instructions) sharedAfter(gone map[int]bool, instead map[int]string, add, others []*piece) string {
	text := in.sharedDoc.text(gone, instead, false)
	for len(add) > 0 { // Those below the same heading go together.
		path, n := add[0].path, 1
		for n < len(add) && samePath(add[n].path, path) {
			n++
		}
		text = in.insert(text, withoutTitles(path, OnlyClaude, learned), add[:n])
		add = add[n:]
	}
	if len(others) == 0 {
		return text
	}
	if d := readDocument("", text); slices.ContainsFunc(d.titles, func(t titleLine) bool { return t.is(in.others) }) {
		return in.under(text, in.others, others)
	}
	return othersFirst(text, in.under("", in.others, others))
}

// othersFirst puts a part that is not for all agents before the first section of a file. A new rule comes at the end, so
// that has to be a place for all.
func othersFirst(text, part string) string {
	d := readDocument("", text)
	line, titles := 0, d.titles
	if d.name != nil {
		line, titles = d.name.end, titles[1:]
	}
	if len(d.pieces) > 0 && d.pieces[0].kind == aGreeting {
		line = d.pieces[0].end
	}
	isSection := len(titles) > 0 && titles[0].level <= 2
	if isSection {
		line = titles[0].line
	}
	head, tail := strings.TrimRight(strings.Join(d.lines[:line], ""), "\n"), strings.Trim(strings.Join(d.lines[line:], ""), "\n")
	if tail != "" && !isSection {
		tail = "## " + forAll + "\n\n" + tail
	}
	all := slices.DeleteFunc([]string{head, strings.Trim(part, "\n"), tail}, func(text string) bool { return text == "" })
	return strings.Join(all, "\n\n") + "\n"
}

// under puts pieces below a heading of their own, each still below the last one that it had.
func (in *Instructions) under(text, heading string, pieces []*piece) string {
	for len(pieces) > 0 {
		path, n := pieces[0].path, 1
		for n < len(pieces) && samePath(pieces[n].path, path) {
			n++
		}
		below := withoutTitles(path, ownHeadings...)
		all := append(make([]title, 0, 1+len(below)), title{2, heading})
		for _, one := range below {
			all = append(all, title{0, one.text}) // One level below the last one.
		}
		text = in.insert(text, all, pieces[:n])
		pieces = pieces[n:]
	}
	return text
}

func samePath(a, b []title) bool {
	return slices.EqualFunc(a, b, func(a, b title) bool { return strings.EqualFold(a.text, b.text) })
}

// insert writes pieces to the end of a part of the text, and makes the headings that are not there.
func (in *Instructions) insert(text string, path []title, pieces []*piece) string {
	d := readDocument("", text)
	at, missing := -1, path
	for n := len(path); n > 0 && at < 0; n-- { // The part itself, or the nearest one above it.
		at = slices.IndexFunc(d.titles, func(t titleLine) bool { return samePath(t.path, path[:n]) && (d.name == nil || t.line != d.name.line) })
		if at >= 0 {
			missing = path[n:]
		}
	}
	if len(path) == 0 {
		at = slices.IndexFunc(d.titles, func(t titleLine) bool { return t.is(forAll) })
	}
	line := d.partEnd(at, len(missing) > 0)
	level := 1
	switch {
	case at >= 0:
		level = d.titles[at].level
	case len(missing) > 0:
		if n := len(d.titles) - 1; n >= 0 && slices.ContainsFunc(ownHeadings[1:], d.titles[n].path[0].is) {
			line = d.titles[slices.IndexFunc(d.titles, func(t titleLine) bool { return t.is(d.titles[n].path[0].text) })].line // What is only for some agents stays last.
		}
		if in.hasOwnName && missing[0].level == 1 || d.name == nil && slices.ContainsFunc(d.titles, func(t titleLine) bool { return t.level == 1 }) {
			level = 0 // Else it would be below a heading of the first level that is about something else.
			missing = append([]title{{1, missing[0].text}}, missing[1:]...)
		}
	}
	if len(missing) == 0 {
		line = d.beforeLists(at, line, pieces[0].text)
	}
	for line > 0 && strings.TrimSpace(d.lines[line-1]) == "" {
		line--
	}
	var out strings.Builder
	for _, one := range missing {
		level = min(max(one.level, level+1), 6)
		out.WriteString("\n" + strings.Repeat("#", level) + " " + one.text + "\n")
	}
	above, isPoint := "", false
	below := ""
	for i := range d.pieces {
		p := &d.pieces[i]
		if len(missing) == 0 && p.end == line {
			above, isPoint = d.rawOf(p), p.isPoint
		}
		if p.line >= line && below == "" && !slices.ContainsFunc(d.titles, func(t titleLine) bool { return t.line >= line && t.line <= p.line }) {
			below = d.rawOf(p)
		}
	}
	for _, p := range pieces {
		if above != "" && joins(above, p.text) {
			out.WriteString("\n" + listEnd + "\n")
			isPoint = false
		}
		if !isPoint || !p.isPoint {
			out.WriteString("\n")
		}
		out.WriteString(p.text)
		above, isPoint = p.text, p.isPoint
	}
	before, after := strings.Join(d.lines[:line], ""), strings.Join(d.lines[line:], "")
	if strings.TrimSpace(after) == "" {
		after = ""
	} else {
		if below != "" && joins(above, below) {
			out.WriteString("\n" + listEnd + "\n")
		}
		if !strings.HasPrefix(after, "\n") {
			out.WriteString("\n")
		}
	}
	return strings.TrimLeft(before+out.String()+after, "\n")
}

// beforeLists returns the line for a new rule in the part of the title at: its end, or the line before the texts that
// would take it in, such as "Never do these:" with a list.
func (d *document) beforeLists(at, end int, text string) int {
	start := 0
	switch {
	case at >= 0:
		start = d.titles[at].end
	case d.name != nil:
		start = d.name.end
	}
	for i := range slices.Backward(d.pieces) {
		p := &d.pieces[i]
		if p.end > end {
			continue
		}
		if p.line < start || p.kind == aManaged || !joins(d.rawOf(p), text) {
			break
		}
		end = p.line
	}
	return end
}

// Edit is the change of the plan, with its way back.
func (p *SharePlan) Edit(in *Instructions) *Edit {
	return &Edit{Form: ReplaceFiles, File: in.SharedFile, Project: in.project, Files: p.Files}
}
