package agentsetup

import (
	"bytes"
	"context"
	"crypto/sha1" //nolint:gosec // G505: Git names its texts by it.
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Rule is one point of a list in an instruction file that is a double, or that names something
// that is gone.
type Rule struct {
	Agent   agentlog.Agent
	Project string
	File    string
	// Line is the number of its first line, from 1.
	Line int
	// Lines is how many it has, with the points below it.
	Lines int
	// Text is the rule on one line.
	Text string
	// SameAs is the file that has the same rule too, with its line, for a double.
	SameAs     string
	SameAsLine int
	// Gone is what the rule names and what is not there any more: a file, or a command with its target.
	Gone string
	// Off takes the rule out of its file, or is nil when its place is not clear.
	Off *Edit

	// last is the number of its last line.
	last int
}

// point is one point of a list, with all that belongs to it.
type point struct {
	file, project string
	line, last    int
	// text is all of it on one line, same is what two points have to share to be the same, and own is
	// its text without the points below it.
	text, same, own string
	hasPoints       bool
	// parent is the line of the point that it is below, or 0.
	parent int
	// noDouble is true for a step of a procedure, and for a line about what stands below it.
	noDouble bool
	// about says what it is about: the headings, the text before the list, the point that is a label for
	// it, and the points above it with their text so far. It is "" for a rule about everything.
	about string
	off   Edit
}

var (
	pointLine = regexp.MustCompile(`^(\s*)((?:[-*+]|\d+[.)])\s+)\S`)
	fence     = regexp.MustCompile("^\\s*(`{3,}|~{3,})(.*)")
	emphasis  = regexp.MustCompile("^[*_]+([\\pL\\pN`\"“'‘])")
	heading   = regexp.MustCompile(`^ {0,3}(#{1,6})\s+(.*)`)
	underline = regexp.MustCompile(`^ {0,3}(-{2,}|=+)\s*$`)
	divider   = regexp.MustCompile(`^\s*((-\s*){3,}|(\*\s*){3,}|=+)$`)
	// block starts something that a line above it can be about.
	block = regexp.MustCompile("^\\s*(```|~~~|\\||>)")
	// noText starts a line that does not go on with the text of the line before.
	noText  = regexp.MustCompile("^\\s*(#{1,6}\\s|```|~~~|<!--|>|\\||(-\\s*){3,}$|(\\*\\s*){3,}$|[-*+]\\s|\\d+[.)]\\s)")
	allBold = regexp.MustCompile(`^(\*\*[^*]+\*\*|__[^_]+__)[:.]?$`)
	inCode  = regexp.MustCompile("`([^`\n]+)`")
	imports = regexp.MustCompile(`(?:^|\s)@([^\s` + "`" + `]+)`)
	// aboutGone is a word of a rule that knows that something is not there.
	aboutGone = regexp.MustCompile(`(?i)\b(removed?|removes|deleted?|deletes|gone|former(ly)?|no longer|never|not?|don't|doesn't|used to|deprecated|legacy|old|instead|renamed?|moved?|if|optional|generated?|generates|creates?|created|writes?|example|e\.g)\b`)
)

const (
	// leastWords is how long a rule is that says the same in two places not by chance.
	leastWords = 6
	// mostLabel is how many words a point has that can be the title of those after it.
	mostLabel = 3
	// gitFor is how long Continua waits for the answers of Git about all projects.
	gitFor = 5 * time.Second
	// mostBuildFiles is for how many files with targets or scripts of a project it looks.
	mostBuildFiles = 200
	// mostGone is for how many paths of a project it asks the history.
	mostGone = 40
)

// sameWords is the text without what does not change its meaning: emphasis, quotes and the marks at
// the end of a sentence.
func sameWords(text string) string {
	const quotes = "`\"'“”‘’"
	words := strings.Fields(text)
	for i, word := range words {
		word = strings.TrimRight(emphasis.ReplaceAllString(word, "$1"), ".,;:!")
		words[i] = strings.TrimRight(strings.TrimLeft(strings.TrimRight(word, "*_"), quotes), quotes)
	}
	return strings.Join(slices.DeleteFunc(words, func(word string) bool { return word == "" }), " ")
}

// hiddenIn says which lines are in a block of code or in a comment, where nothing is a rule.
func hiddenIn(lines []string) []bool {
	hidden, _ := hiddenBy(lines)
	return hidden
}

// hiddenBy is hiddenIn, and also says which lines are in a comment.
func hiddenBy(lines []string) (hidden, isComment []bool) {
	hidden, isComment = make([]bool, len(lines)), make([]bool, len(lines))
	open, comment := "", false
	for i, line := range lines {
		m := fence.FindStringSubmatch(line)
		switch {
		case open != "":
			hidden[i] = true
			if len(m) > 0 && strings.HasPrefix(m[1], open) && strings.TrimSpace(m[2]) == "" {
				open = ""
			}
		case comment:
			hidden[i], isComment[i], comment = true, true, !strings.Contains(line, "-->")
		case m != nil:
			hidden[i], open = true, m[1]
		default:
			if at := strings.LastIndex(line, "<!--"); at >= 0 {
				hidden[i] = strings.HasPrefix(strings.TrimSpace(line), "<!--")
				isComment[i] = hidden[i]
				comment = !strings.Contains(line[at:], "-->")
			}
		}
	}
	return hidden, isComment
}

// pointsOf returns the points of the lists in a file. What a program keeps up to date, between two
// comments with a start and an end, is not the rule of the user.
func pointsOf(file, project string) (points []point) {
	data := textAt(file)
	if !utf8.Valid(data) {
		return nil
	}
	lines := strings.SplitAfter(string(data), "\n")
	hidden := hiddenIn(lines)
	var headings [7]string
	intro, titles := "", 0
	label, labelWidth := "", 0
	// above has the points that the next one can be below.
	type parent struct {
		end, width int
		line       int
		text       string
	}
	var above []parent
	var titleOf []string
	kept := false
	for i, line := range lines {
		if upper := strings.ToUpper(line); strings.Contains(line, "<!--") {
			kept = kept && !strings.Contains(upper, "END") || !kept && (strings.Contains(upper, "START") || strings.Contains(upper, "BEGIN"))
		}
		if hidden[i] || strings.TrimSpace(line) == "" {
			continue
		}
		above = slices.DeleteFunc(above, func(p parent) bool { return p.end <= i })
		m := pointLine.FindStringSubmatch(line)
		if len(m) == 0 || len(above) == 0 && widthOf(m[1]) >= 4 { // Else it is code.
			if level, text := headingAt(lines, i); level > 0 {
				headings[level], intro, label = text, "", ""
				clear(headings[level+1:])
				if level == 1 {
					titles++
				}
				continue
			}
			text := strings.TrimSpace(line)
			switch {
			case divider.MatchString(text):
			case len(above) > 0:
				above[len(above)-1].text += "\n" + text
			case i > 0 && strings.TrimSpace(lines[i-1]) != "" && !pointLine.MatchString(lines[i-1]):
				intro += "\n" + text
			default:
				intro, label = text, "" // Such as "In the web app:" before a list.
			}
			continue
		}
		width := widthOf(m[1])
		above = slices.DeleteFunc(above, func(p parent) bool { return p.width >= width })
		end := pointEnd(lines, i, width)
		whole := strings.Join(lines[i:end], "")
		if !kept && !strings.Contains(whole, "<!--") {
			p := point{file: file, project: project, line: i + 1, last: end}
			p.text = strings.Join(strings.Fields(whole[len(m[1])+len(m[2]):]), " ")
			p.same = sameWords(p.text)
			next := i + 1
			for next < end && (hidden[next] || !pointLine.MatchString(lines[next])) {
				next++
			}
			p.own, p.hasPoints = strings.Join(strings.Fields(strings.Join(lines[i:next], "")), " "), next < end
			below := end
			for below < len(lines) && strings.TrimSpace(lines[below]) == "" {
				below++
			}
			p.noDouble = m[2][0] >= '0' && m[2][0] <= '9' || strings.HasSuffix(p.text, ":") || block.MatchString(at(lines, below))
			about := slices.DeleteFunc(append(slices.Clone(headings[2:]), intro), func(text string) bool { return text == "" })
			for _, one := range above {
				about, p.parent = append(about, one.text), one.line
			}
			if width < labelWidth {
				label = ""
			}
			if isLabel := len(strings.Fields(p.same)) <= mostLabel && !strings.HasSuffix(p.text, ".") || strings.HasSuffix(p.text, ":") || allBold.MatchString(p.text); isLabel {
				label, labelWidth = p.text, width
			} else if label != "" {
				about = append(about, label)
			}
			p.about = strings.Join(about, "\n")
			p.off = Edit{Form: CutLines, File: file, Project: project, Lines: whole, Before: lastText(lines[:i]), After: firstText(lines[end:])}
			points, titleOf = append(points, p), append(titleOf, headings[1])
		}
		above = append(above, parent{end: end, width: width, line: i + 1, text: strings.TrimSpace(line)})
	}
	if titles > 1 { // Else it is the title of the file.
		for i := range points {
			points[i].about = strings.TrimSpace(titleOf[i] + "\n" + points[i].about)
		}
	}
	return points
}

// headingAt returns the level of a heading, or 0.
func headingAt(lines []string, i int) (level int, text string) {
	if m := heading.FindStringSubmatch(lines[i]); m != nil {
		return len(m[1]), strings.TrimSpace(m[2])
	}
	if m := underline.FindStringSubmatch(at(lines, i+1)); m != nil && strings.TrimSpace(lines[i]) != "" && !noText.MatchString(lines[i]) {
		if m[1][0] == '=' {
			return 1, strings.TrimSpace(lines[i])
		}
		return 2, strings.TrimSpace(lines[i])
	}
	return 0, ""
}

// pointEnd returns the first line that does not belong to the point at line i any more: what is
// indented more belongs to it, also after an empty line, and so does a line that goes on with its text.
func pointEnd(lines []string, i, width int) int {
	end := i + 1
	for end < len(lines) {
		next := end
		for next < len(lines) && strings.TrimSpace(lines[next]) == "" {
			next++
		}
		if next == len(lines) {
			return end
		}
		if widthOf(indentOf(lines[next])) <= width && (next > end || noText.MatchString(lines[next])) {
			return end
		}
		end = next + 1
	}
	return end
}

func at(lines []string, i int) string {
	if i < len(lines) {
		return lines[i]
	}
	return ""
}

func indentOf(line string) string { return line[:len(line)-len(strings.TrimLeft(line, " \t"))] }

func widthOf(indent string) int { return len(strings.ReplaceAll(indent, "\t", "    ")) }

// projectRules looks at the instruction files of a project. For the doubles, a file only counts
// beside another one when the agent reads both.
func (r *reader) projectRules(project string) {
	shared := filepath.Join(project, "AGENTS.md")
	var claude []string
	importsShared := false
	for _, name := range []string{"CLAUDE.md", ".claude/CLAUDE.md", "CLAUDE.local.md"} {
		file := filepath.Join(project, name)
		text := textAt(file)
		if text == nil || slices.ContainsFunc(append(claude, shared), func(other string) bool { return sameFile(file, other) }) {
			continue
		}
		claude = append(claude, file)
		lines := strings.SplitAfter(string(text), "\n")
		for i, isHidden := range hiddenIn(lines) {
			if isHidden {
				lines[i] = ""
			}
		}
		for _, m := range imports.FindAllStringSubmatch(inCode.ReplaceAllString(strings.Join(lines, ""), ""), -1) {
			importsShared = importsShared || filepath.Join(filepath.Dir(file), filepath.FromSlash(m[1])) == shared
		}
	}
	var all [][]point
	if textAt(shared) != nil {
		points := pointsOf(shared, project)
		r.doubles(agentlog.Codex, points)
		if importsShared || len(claude) == 0 {
			all = append(all, points)
		}
		r.gone(agentlog.Codex, project, points)
	}
	inShared := 0
	if len(all) > 0 {
		inShared = len(all[0])
	}
	var ofClaude []point
	for _, file := range claude {
		points := pointsOf(file, project)
		all, ofClaude = append(all, points), append(ofClaude, points...)
	}
	r.doublesAfter(agentlog.ClaudeCode, slices.Concat(all...), inShared)
	r.gone(agentlog.ClaudeCode, project, ofClaude)
}

func sameFile(a, b string) bool {
	one, err := os.Stat(a)
	other, err2 := os.Stat(b)
	return err == nil && err2 == nil && os.SameFile(one, other)
}

func (r *reader) doubles(agent agentlog.Agent, points []point) { r.doublesAfter(agent, points, 0) }

// isIn is true when two points with the same words are double: the other one is about the same thing or
// about everything. A part of another point is double only in that one, because the point needs it.
func (p *point) isIn(other *point) bool {
	if p.parent > 0 {
		return p.file == other.file && p.parent == other.parent && p.about == other.about
	}
	return other.about == "" || other.about == p.about
}

// doublesAfter adds the points from number n on that say the same as one before.
func (r *reader) doublesAfter(agent agentlog.Agent, points []point, n int) {
	before := map[string][]*point{}
	for i := range points {
		p := &points[i]
		if p.noDouble || len(strings.Fields(p.same)) < leastWords {
			continue
		}
		at := slices.IndexFunc(before[p.same], p.isIn)
		if at < 0 {
			before[p.same] = append(before[p.same], p)
			continue
		}
		if i >= n {
			rule := p.rule(agent)
			rule.SameAs, rule.SameAsLine = before[p.same][at].file, before[p.same][at].line
			r.add(rule)
		}
	}
}

func (p *point) rule(agent agentlog.Agent) *Rule {
	off := p.off
	return &Rule{Agent: agent, Project: p.project, File: p.file, Line: p.line, Lines: p.last - p.line + 1, Text: p.text, Off: &off, last: p.last}
}

func (r *reader) hasRule(rule *Rule) bool {
	return slices.ContainsFunc(r.Rules, func(other Rule) bool {
		return other.File == rule.File && other.Line <= rule.Line && rule.last <= other.last
	})
}

// add leaves out a rule that is in one of the others already, such as one below it.
func (r *reader) add(rule *Rule) {
	if r.hasRule(rule) {
		return
	}
	if rule.Off.Try() != nil {
		rule.Off = nil // Its lines are there two times, with the same lines around them.
	}
	r.Rules = append(r.Rules, *rule)
}

var (
	makeCall = regexp.MustCompile(`^make ([A-Za-z0-9][\w./-]*)(?:\s|$)`)
	// yarn and bun run files and programs with the same words.
	runCall   = regexp.MustCompile(`^(p?npm) run ([A-Za-z0-9][\w:.-]*)(?:\s|$)`)
	makeRule  = regexp.MustCompile(`(?m)^([^\s#:=][^#:=\n]*):(?:[^=]|$)`)
	makeOpen  = regexp.MustCompile(`(?m)^\s*-?s?include\b|^[^\s#]*%[^\n]*:|^[^\s#][^\n:]*\$[^\n]*:|\$\(eval|^\.DEFAULT\s*:`)
	pathInDoc = regexp.MustCompile(`^(?:\./)?[\w.-]+(?:/[\w.-]+)+/?$`)
)

// gone adds the rules that name a target, a script or a file that the project does not have any
// more, in any of its folders. For a file the history of Git has to know it, because a rule can name
// many things that look like a path.
func (r *reader) gone(agent agentlog.Agent, project string, points []point) {
	var tree *files
	asked := 0
	for i := range points {
		p := &points[i]
		// A point with others below it would take them along.
		if p.hasPoints || aboutGone.MatchString(inCode.ReplaceAllString(p.about+" "+p.own, "")) {
			continue
		}
		for _, code := range inCode.FindAllStringSubmatch(p.own, -1) {
			if !canBeGone(code[1]) {
				continue
			}
			if tree == nil {
				tree = r.filesOf(project)
			}
			if what := r.goneIn(tree, code[1], "", &asked); what != "" {
				rule := p.rule(agent)
				rule.Gone = what
				r.add(rule)
				break
			}
		}
	}
}

// canBeGone is true for a piece of code that goneIn can say something about.
func canBeGone(text string) bool {
	return makeCall.MatchString(text) || runCall.MatchString(text) || isPath(text)
}

func isPath(text string) bool { return pathInDoc.MatchString(text) && !strings.Contains(text, "..") }

// goneIn returns what a piece of code names and what the project does not have any more, or "". A
// path can also be one from the folder of a skill, whose text can name targets of other projects, so there
// the history has to know them too. asked counts the questions to Git.
func (r *reader) goneIn(tree *files, text, folder string, asked *int) string {
	call, run := makeCall.FindStringSubmatch(text), runCall.FindStringSubmatch(text)
	// Git does not list the files of the other repositories.
	if !canBeGone(text) || slices.Contains(tree.names, ".gitmodules") {
		return ""
	}
	missing := false
	switch {
	case call != nil:
		text = "make " + call[1]
		targets := tree.targets()
		missing = len(targets) > 0 && !targets[call[1]] && !tree.has(call[1]) &&
			(folder == "" || r.wasDefined(tree, `(^|[[:space:]])`+regexp.QuoteMeta(call[1])+`[[:space:]]*:`, asked, "**/makefile", "**/GNUmakefile"))
	case run != nil:
		text = run[1] + " run " + run[2]
		scripts := tree.scripts()
		missing = len(scripts) > 0 && !scripts[run[2]] && run[2] != "env" &&
			(folder == "" || r.wasDefined(tree, `"`+regexp.QuoteMeta(run[2])+`"[[:space:]]*:`, asked, "**/package.json"))
	case !tree.has(text) && *asked < mostGone && (folder == "" || isGone(folder, text)):
		*asked++
		path := strings.TrimSuffix(strings.TrimPrefix(text, "./"), "/")
		// A build makes an ignored one again.
		missing = r.wasInGit(tree, path) && r.isNotIgnored(tree, path)
	}
	if !missing {
		return ""
	}
	return text
}

// files are those that Git knows in a project, and the new ones that it does not ignore.
type files struct {
	project string
	// names is empty when Git gives no answer.
	names []string
	// deleted has those of the names that are gone from the disk. Git leaves out some files itself.
	deleted                  map[string]bool
	targetNames, scriptNames map[string]bool
	// head is what headOf returned, and nil before.
	head *head
}

func (r *reader) filesOf(project string) *files {
	list := func(what ...string) []string {
		out := r.git(project, append([]string{"ls-files", "-z"}, what...)...)
		return strings.FieldsFunc(out, func(c rune) bool { return c == 0 })
	}
	f := &files{project: project, deleted: map[string]bool{}, names: list("--cached", "--others", "--exclude-standard")}
	for _, name := range list("--deleted") {
		f.deleted[name] = true
	}
	return f
}

// hasOutsideSkills is has without the files that skills bring for themselves.
func (f *files) hasOutsideSkills(path string) bool {
	path = strings.TrimPrefix(path, "./")
	if _, err := os.Lstat(filepath.Join(f.project, filepath.FromSlash(path))); !errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return slices.ContainsFunc(f.names, func(name string) bool {
		return strings.HasSuffix(name, path) && !f.deleted[name] && strings.HasSuffix("/"+name, "/"+path) && !strings.Contains("/"+name, "/skills/")
	})
}

// mayStart is false when the project does not have the target, the script or the file that a command
// starts. It is true when Continua can't tell.
func (f *files) mayStart(text string) bool {
	if call := makeCall.FindStringSubmatch(text); call != nil {
		targets := f.targets()
		return len(targets) == 0 || targets[call[1]]
	}
	if run := runCall.FindStringSubmatch(text); run != nil {
		scripts := f.scripts()
		return len(scripts) == 0 || scripts[run[2]]
	}
	return isPath(text) && f.has(text)
}

// has is true for a file or a folder, from the top of the project or from any folder in it.
func (f *files) has(path string) bool {
	path = strings.TrimSuffix(strings.TrimPrefix(path, "./"), "/")
	if _, err := os.Lstat(filepath.Join(f.project, filepath.FromSlash(path))); !errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return slices.ContainsFunc(f.names, func(name string) bool {
		return strings.Contains(name, path) && !f.deleted[name] && strings.Contains("/"+name+"/", "/"+path+"/")
	})
}

// each returns the texts of the files with one of these names, and false when it does not know all.
func (f *files) each(isOne func(name string) bool) (texts [][]byte, ok bool) {
	names := map[string]bool{}
	for _, name := range f.names {
		if isOne(filepath.Base(name)) && !f.deleted[name] {
			names[name] = true
		}
	}
	// A folder that Git ignores, or with a repository of its own, can have one too.
	entries, err := filepath.Glob(filepath.Join(globbed.Replace(f.project), "*", "*"))
	if err != nil || len(f.names) == 0 {
		return nil, false
	}
	for _, path := range entries {
		if name, err := filepath.Rel(f.project, path); err == nil && isOne(filepath.Base(name)) {
			names[filepath.ToSlash(name)] = true
		}
	}
	if len(names) > mostBuildFiles {
		return nil, false
	}
	for name := range names {
		text := textAt(filepath.Join(f.project, filepath.FromSlash(name)))
		if text == nil {
			return nil, false
		}
		texts = append(texts, bytes.ReplaceAll(text, []byte("\\\n"), []byte(" ")))
	}
	return texts, true
}

// globbed makes a path one without signs for filepath.Glob.
var globbed = strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`)

// targets returns the targets of all Makefiles, or an empty map when there can be others.
func (f *files) targets() map[string]bool {
	if f.targetNames != nil {
		return f.targetNames
	}
	f.targetNames = map[string]bool{}
	texts, ok := f.each(func(name string) bool { return strings.EqualFold(name, "makefile") || name == "GNUmakefile" })
	if !ok || slices.ContainsFunc(texts, makeOpen.Match) {
		return f.targetNames
	}
	for _, text := range texts {
		for _, m := range makeRule.FindAllStringSubmatch(string(text), -1) {
			for _, target := range strings.Fields(m[1]) {
				f.targetNames[target] = true
			}
		}
	}
	return f.targetNames
}

// scripts returns the scripts of every package.json, or an empty map without any.
func (f *files) scripts() map[string]bool {
	if f.scriptNames != nil {
		return f.scriptNames
	}
	f.scriptNames = map[string]bool{}
	texts, ok := f.each(func(name string) bool { return name == "package.json" })
	if !ok {
		return f.scriptNames
	}
	for _, text := range texts {
		var file struct{ Scripts map[string]string }
		if json.Unmarshal(text, &file) != nil {
			clear(f.scriptNames)
			return f.scriptNames
		}
		for name := range file.Scripts {
			f.scriptNames[name] = true
		}
	}
	return f.scriptNames
}

// wasInGit is true for a path that a commit of the branch had.
func (r *reader) wasInGit(tree *files, path string) bool {
	return r.inHistory(tree, []string{"--literal-pathspecs", "log"}, path)
}

// wasDefined is true when a commit of the branch changed a line like this in one of these files.
func (r *reader) wasDefined(tree *files, line string, asked *int, names ...string) bool {
	if *asked >= mostGone {
		return false
	}
	*asked++
	paths := make([]string, len(names))
	for i, name := range names {
		paths[i] = ":(icase,glob)" + name
	}
	return r.inHistory(tree, []string{"log", "--no-textconv", "--no-ext-diff", "-G" + line}, paths...)
}

// inHistory is true when Git finds a commit with this command. It can have to look at each commit of the branch
// for that, and each page asks the same again, so the answers are kept.
func (r *reader) inHistory(tree *files, command []string, paths ...string) bool {
	head := r.headOf(tree)
	if head.commit == "" {
		return false
	}
	args := slices.Concat(command, []string{"-1", "--format=%H", head.commit, "--"}, paths)
	question := strings.Join(slices.Concat([]string{tree.project}, args), "\x00")
	if found, ok := history.get(question); ok {
		return found
	}
	out, err := gitOutput(r.ctx, tree.project, args...)
	if err != nil {
		return false // Such as when the time is over. The next page asks again.
	}
	found := strings.TrimSpace(out) != ""
	if !head.isShallow {
		history.put(question, found)
	}
	return found
}

// head is the last commit of a branch.
type head struct {
	// commit is "" without one.
	commit string
	// isShallow is true when a part of the history is missing. It can come later, with the same commit.
	isShallow bool
}

func (r *reader) headOf(tree *files) head {
	if tree.head == nil {
		tree.head = &head{}
		if out := strings.Fields(r.git(tree.project, "rev-parse", "HEAD", "--is-shallow-repository")); len(out) == 2 {
			tree.head = &head{commit: out[0], isShallow: out[1] != "false"}
		}
	}
	return *tree.head
}

// isNotIgnored is false when Git ignores the path, and also when Git does not say it.
func (r *reader) isNotIgnored(tree *files, path string) bool {
	_, err := gitOutput(r.ctx, tree.project, "check-ignore", "--no-index", "--", path)
	return isNo(err)
}

// historyAnswers keeps what Git said about the history of the projects.
type historyAnswers struct {
	mu    sync.Mutex
	found map[string]bool
}

// mostAnswers is after how many answers it starts again. Each commit of a project has its own ones.
const mostAnswers = 20_000

var history historyAnswers

func (h *historyAnswers) get(question string) (found, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	found, ok = h.found[question]
	return found, ok
}

func (h *historyAnswers) put(question string, found bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.found == nil || len(h.found) >= mostAnswers {
		h.found = map[string]bool{}
	}
	h.found[question] = found
}

// git returns what a command of Git writes, or "" when it fails or takes too long.
func (r *reader) git(project string, args ...string) string { return git(r.ctx, project, args...) }

// InGit returns those of the files whose present text Git has, so that it can bring that back. A file that Git ignores,
// that nobody added yet or that has other text since is not among them, and none is when Git does not answer in time.
func InGit(ctx context.Context, files []string) map[string]bool {
	ctx, cancel := context.WithTimeout(ctx, gitFor)
	defer cancel()
	has := map[string]bool{}
	for _, file := range files {
		// The answer is "100644 <hash> 0\t<name>". `git diff` says more, but can start programs of the repository.
		of := strings.Fields(git(ctx, filepath.Dir(file), "--literal-pathspecs", "ls-files", "--stage", "--", filepath.Base(file)))
		if len(of) < 2 {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		data = append([]byte("blob "+strconv.Itoa(len(data))+"\x00"), data...)
		hash := fmt.Sprintf("%x", sha1.Sum(data)) //nolint:gosec // G401: the name that Git gives it.
		if len(of[1]) == 2*sha256.Size {
			hash = fmt.Sprintf("%x", sha256.Sum256(data))
		}
		has[file] = of[1] == hash
	}
	return has
}

// CanCommit reports whether Git would take the file into a commit. It is false for one that it ignores, outside of a
// repository, and when Git does not answer in time.
func CanCommit(ctx context.Context, file string) bool {
	ctx, cancel := context.WithTimeout(ctx, gitFor)
	defer cancel()
	_, err := gitOutput(ctx, filepath.Dir(file), "check-ignore", "--quiet", "--", filepath.Base(file))
	return isNo(err)
}

// isNo reports whether Git answered a question with no, and did not fail.
func isNo(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

// git returns "" when Git fails.
func git(ctx context.Context, folder string, args ...string) string {
	out, err := gitOutput(ctx, folder, args...)
	if err != nil {
		return ""
	}
	return out
}

func gitOutput(ctx context.Context, folder string, args ...string) (string, error) {
	// The settings of a repository can name programs to start. These commands start none of them but
	// these two.
	git := exec.CommandContext(ctx, "git", slices.Concat([]string{ //nolint:gosec // G204: a path is an argument after "--".
		"--no-pager", "-c", "core.fsmonitor=false", "-c", "log.showSignature=false", "-C", folder,
	}, args)...)
	git.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0")
	git.WaitDelay = time.Second
	out, err := git.Output()
	return string(out), err
}
