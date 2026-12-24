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
	// Open are the ids of the pairs without a pick. Both rules of such a pair are in the files.
	Open []string
	// All, Claude and Others are how many rules have each place, and Moved how many reach an agent that did not get them.
	All, Claude, Others, Moved int
	// TooLong is true when Codex would not read all of AGENTS.md.
	TooLong bool
	// Token is another one when the files or the plan changed.
	Token string
}

// Plan says what the files become with these choices, and changes nothing.
func (in *Instructions) Plan(places *Places, agents []agentlog.Agent, choices *Choices) (*SharePlan, error) {
	if in.State == SharedByTool || in.Trouble != "" || in.claudeDoc == nil || in.claude == nil && in.shared == nil || in.State == SharedAlready && !in.hasImport {
		return nil, ErrCantShare
	}
	plan := &SharePlan{}
	goneClaude, goneShared, instead := map[int]bool{}, map[int]bool{}, map[int]string{}
	var add, others, stay []*piece
	paired := map[string]bool{}
	for i := range in.Pairs {
		pair := &in.Pairs[i]
		claude, shared := &in.Rules[in.at(pair.Claude)], &in.Rules[in.at(pair.Shared)]
		switch choices.Picks[pair.ID()] {
		case PickClaude:
			instead[shared.inShared] = in.claudeDoc.pieces[claude.inClaude].text
			fallthrough
		case PickShared:
			goneClaude[claude.inClaude] = true
			paired[pair.Claude], paired[pair.Shared] = true, true
			plan.All++
			plan.Moved++
		case PickBoth:
		default:
			plan.Open = append(plan.Open, pair.ID())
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
		}
		switch place {
		case PlaceClaude:
			plan.Claude++
			if in.hasImport && rule.Place == PlaceAll { // Below its heading, nobody takes it for a new one again.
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
				if rule.inShared < 0 {
					add = append(add, &in.claudeDoc.pieces[rule.inClaude])
				}
			}
		}
	}
	claude, shared := in.claudeAfter(goneClaude), ""
	if len(stay) > 0 {
		claude = in.importLast(in.under(claude, OnlyClaude, stay))
	}
	if in.shared == nil {
		// Nearly all of the file is for all agents, so it keeps its form.
		keep := map[int]bool{}
		for i := range in.claudeDoc.pieces {
			p := &in.claudeDoc.pieces[i]
			keep[i] = !goneClaude[i] && (p.kind == aRule || p.kind == aManaged) || p.kind == anImport
		}
		shared = in.claudeDoc.text(keep, nil, false)
		if name := in.claudeDoc.name; name != nil && strings.EqualFold(name.text, claudeName) {
			shared = strings.Replace(shared, name.text, sharedName, 1)
		}
		shared = strings.TrimLeft(strings.Replace(shared, greeting, neutral, 1), "\n")
	} else {
		shared = in.sharedAfter(goneShared, instead, add, others)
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

func (in *Instructions) addFile(plan *SharePlan, file string, before *string, after string) {
	if before != nil && withoutEnd(*before) == withoutEnd(after) || before == nil && strings.TrimSpace(after) == "" {
		return
	}
	plan.Files = append(plan.Files, Replacement{File: file, Project: in.project, Before: before, After: &after})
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
	for i := range d.pieces {
		if kind := d.pieces[i].kind; kind != aRule && kind != aManaged { // They were about the whole file.
			gone[i] = true
		}
	}
	text := in.importLine() + "\n"
	if left := strings.Trim(d.text(gone, nil, true), "\n"); left != "" {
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
	for i := range instead {
		gone[i] = true
	}
	kept := map[int]bool{}
	for i := range gone {
		kept[i] = gone[i] && instead[i] == ""
	}
	text := in.sharedDoc.text(kept, instead, false)
	for len(add) > 0 { // Those below the same heading go together.
		path, n := add[0].path, 1
		for n < len(add) && samePath(add[n].path, path) {
			n++
		}
		text = in.insert(text, path, add[:n])
		add = add[n:]
	}
	return in.under(text, in.others, others)
}

// under puts pieces below a heading of their own, each still below the last one that it had.
func (in *Instructions) under(text, heading string, pieces []*piece) string {
	for len(pieces) > 0 {
		path, n := pieces[0].path, 1
		for n < len(pieces) && samePath(pieces[n].path, path) {
			n++
		}
		all := []title{{2, heading}}
		if len(path) > 0 {
			all = append(all, title{3, path[len(path)-1].text})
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
	line := d.partEnd(at, len(missing) > 0)
	if at < 0 && len(missing) > 0 {
		if own := slices.IndexFunc(d.titles, func(t titleLine) bool { return strings.EqualFold(t.text, in.others) }); own >= 0 {
			line = d.titles[own].line // What is only for some agents stays last.
			for line > 0 && strings.TrimSpace(d.lines[line-1]) == "" {
				line--
			}
		}
	}
	var out strings.Builder
	level := 1
	if at >= 0 {
		level = d.titles[at].level
	}
	for _, one := range missing {
		level = min(max(one.level, level+1), 6)
		out.WriteString("\n" + strings.Repeat("#", level) + " " + one.text + "\n")
	}
	isFirst, afterPoint := len(missing) > 0, false
	if !isFirst && line > 0 {
		for i := range d.pieces {
			if p := &d.pieces[i]; p.end == line {
				afterPoint = p.isPoint
			}
		}
	}
	for _, p := range pieces {
		if line > 0 && (isFirst || !afterPoint || !p.isPoint) || line == 0 && out.Len() > 0 {
			out.WriteString("\n")
		}
		out.WriteString(p.text)
		isFirst, afterPoint = false, p.isPoint
	}
	before, after := strings.Join(d.lines[:line], ""), strings.Join(d.lines[line:], "")
	if strings.TrimSpace(after) != "" && !strings.HasPrefix(after, "\n") {
		out.WriteString("\n")
	}
	if before == "" {
		return strings.TrimLeft(out.String(), "\n") + after
	}
	return before + out.String() + after
}

// Edit is the change of the plan, with its way back.
func (p *SharePlan) Edit(in *Instructions) *Edit {
	return &Edit{Form: ReplaceFiles, File: in.SharedFile, Project: in.project, Files: p.Files}
}
