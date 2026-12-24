package agentsetup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Skill is what the file of a skill says.
type Skill struct {
	// Description has all that the agent sees of it before it opens the skill.
	Description string
	// OnlyComment is true when it has no description and its text begins with a comment. Claude Code shows the agent the
	// first line of a skill without a description, so that is the comment.
	OnlyComment bool
	// BehindComment is true when that comment stands before a description, which the agent then does not see.
	BehindComment bool
	// OnlyUser is true when the agent may not open it itself.
	OnlyUser bool
	// OnlyName is true when a setting of the user takes the description out of the list.
	OnlyName bool
	// Commands has the lines of code that it says to run, each one time. Only ReadSkills finds them.
	Commands []Command
	// Gone has what it names and what is not there any more. Only ReadSkills finds it.
	Gone []Gone

	text string
	// bytes is the length of the description alone.
	bytes int
}

// Command is a line of code in a skill.
type Command struct {
	Text string
	// MayBeThere is true when the project has the target or the script that the line starts, and also when
	// nothing says whether it has.
	MayBeThere bool
}

// Gone is a file, a target or a script that a skill names.
type Gone struct {
	What string
	// Line is where the skill names it, from 1.
	Line int
	// InSkill is true for a file that the skill should bring itself.
	InSkill bool
}

// onlyUserStarts reads the setting that Codex has for the same thing as OnlyUser.
func onlyUserStarts(folder string) bool {
	var about struct {
		Policy struct {
			AllowImplicitInvocation *bool `yaml:"allow_implicit_invocation"`
		}
	}
	allowed := yaml.Unmarshal(textAt(filepath.Join(folder, "agents", "openai.yaml")), &about) != nil || about.Policy.AllowImplicitInvocation == nil ||
		*about.Policy.AllowImplicitInvocation
	return !allowed
}

var (
	// docLink is a link of Markdown to a file beside it.
	docLink    = regexp.MustCompile(`\]\(([\w./-]+\.\w+)(?:#[\w-]*)?(?:\s+"[^"]*")?\)`)
	linkTarget = regexp.MustCompile(`\]\([^)]*\)`)
	comment    = regexp.MustCompile(`<!--.*?(?:-->|$)`)
	// shellCode is what stands after the fence of shell code.
	shellCode = regexp.MustCompile(`^\s*(?:ba?sh|sh|shell|zsh|console|terminal|shell-session)\b`)
	// holder is in a command that has to be filled in first, or in a path that is no real one.
	holder = regexp.MustCompile(`<[^>]*>|\{|\.\.\.|…|\[|\$|(?:^|\s)[A-Z][A-Z_]+(?:\s|$)|(?i:\b(?:your|my|foo|bar|xxx|path/to)\b)|(?i:(?:^|[\s/])(?:target|script|name|title|file|example)(?:\.\w+)?(?:\s|$))`)
	isWord = regexp.MustCompile(`^[a-z][\w.-]*$`)
	// warned is in a text that says not to run something, or what to do when it fails.
	warned      = regexp.MustCompile(`(?i)\b(never|not|don['’]t|doesn['’]t|avoid|wrong|bad|broken|forbidden|fail(s|ed|ure)?|removed|deleted|gone|no longer|deprecated|legacy|old|instead|(an)?other (repo(sitory)?|project|folder))\b`)
	sentenceEnd = regexp.MustCompile(`[.!?]\s`)
	// heredoc starts a text inside of shell code, up to a line with its word.
	heredoc = regexp.MustCompile(`<<-?\s*["'\\]?(\w+)["']?`)
	// leaves is a command after which the next ones run in another place.
	leaves = regexp.MustCompile(`(?:^|(?:&&|;)\s*)(?:cd|pushd|ssh|docker (?:run|exec|compose exec))\s`)
	// skillFolder starts a path to a file that a skill brings.
	skillFolder = regexp.MustCompile(`^(?:\./)?(?:references?|scripts?|assets|templates|examples|resources)/`)
)

// nearText is how much of the text before and after a piece of code can be its sentence.
const nearText = 600

// codeLine is a line of code or a link in a skill, and what the text around it says.
type codeLine struct {
	text string
	// about is its sentence, and above has the heading and the sentence that starts the list.
	about, above string
	number       int
	// isHere is true for a command that runs in the folder of the project, as far as the text says.
	isHere bool
}

// isWarned is true when the text can say that the code does not work, or not to use it.
func (c *codeLine) isWarned() bool { return warned.MatchString(c.about + "\n" + c.above) }

// isClear is true for code that the text says to use as it is.
func (c *codeLine) isClear() bool {
	return !c.isWarned() && !aboutGone.MatchString(c.about) && !holder.MatchString(c.text)
}

// checkSkills looks in the text of each skill for commands, and for what it names and what is gone. A
// text can name anything, so what is gone has to be in the history of Git, or in a folder that only the
// skill itself can bring.
func (r *reader) checkSkills() {
	var parts [][]*Item
	partOf := map[string]int{}
	for i := range r.Items {
		item := &r.Items[i]
		if item.Kind != agentlog.Skill || item.IsOff {
			continue
		}
		part, ok := partOf[item.Project]
		if !ok || item.Project == "" { // Those of the user share nothing.
			part = len(parts)
			parts, partOf[item.Project] = append(parts, nil), part
		}
		parts[part] = append(parts[part], item)
	}
	atOnce(len(parts), func(i int) { r.checkSkillsOf(parts[i][0].Project, parts[i]) })
}

// checkSkillsOf is checkSkills for some skills of one project, or of the user.
func (r *reader) checkSkillsOf(project string, items []*Item) {
	tree := sync.OnceValue(func() *files { return r.filesOf(project) })
	count := 0 // Of the questions to Git.
	for _, item := range items {
		codes, links := partsOf(item.Skill.text)
		folder := filepath.Dir(item.File)
		// The skill brought this file once.
		isLost := func(path string) bool {
			if project == "" || tree().hasOutsideSkills(path) || count >= mostGone {
				return false
			}
			count++
			inGit := pathInProject(project, folder, path)
			return inGit != "" && r.wasInGit(tree(), inGit)
		}
		for j := range links {
			link := &links[j]
			if !link.isClear() || !isGone(folder, link.text) {
				continue
			}
			inSkill := skillFolder.MatchString(link.text) && (project == "" || !tree().hasOutsideSkills(link.text))
			if inSkill || isLost(link.text) {
				item.Skill.add(Gone{What: link.text, Line: link.number, InSkill: true})
			}
		}
		for j := range codes {
			code := &codes[j]
			start := startsWith(code.text)
			// Nothing says in which project the commands of a skill of the user should run.
			if project == "" || !code.isClear() || !canBeGone(start) {
				continue
			}
			if skillFolder.MatchString(start) && isGone(folder, start) && isLost(start) {
				item.Skill.add(Gone{What: start, Line: code.number, InSkill: true})
			} else if code.isHere {
				if what := r.goneIn(tree(), start, folder, &count); what != "" {
					item.Skill.add(Gone{What: what, Line: code.number})
				}
			}
		}
		for _, text := range commandsIn(codes) {
			command := Command{Text: text}
			if start := startsWith(text); canBeGone(start) {
				command.MayBeThere = project == "" || tree().mayStart(start)
			}
			item.Skill.Commands = append(item.Skill.Commands, command)
		}
	}
}

// pathInProject returns the path that Git has for a file of a skill, or "" when it is outside.
func pathInProject(project, folder, path string) string {
	top, err := filepath.EvalSymlinks(project)
	resolved, err2 := filepath.EvalSymlinks(folder)
	if err != nil || err2 != nil {
		return ""
	}
	name, err := filepath.Rel(top, filepath.Join(resolved, filepath.FromSlash(path)))
	if err != nil || !filepath.IsLocal(name) {
		return ""
	}
	return filepath.ToSlash(name)
}

// commandsIn returns the commands that a skill says to run, without those that it warns of.
func commandsIn(codes []codeLine) (commands []string) {
	isOut := map[string]bool{}
	for i := range codes {
		isOut[codes[i].text] = isOut[codes[i].text] || codes[i].isWarned()
	}
	for i := range codes {
		text := codes[i].text
		if words := strings.Fields(text); isOut[text] || len(words) < 2 || !isWord.MatchString(words[0]) || holder.MatchString(text) {
			continue
		}
		isOut[text] = true
		commands = append(commands, text)
	}
	return commands
}

// startsWith returns the script that a line of code starts, or the whole line.
func startsWith(code string) string {
	words := strings.Fields(code)
	if len(words) > 1 && slices.Contains([]string{"bash", "sh", "zsh", "python", "python3", "node", "source", "."}, words[0]) {
		words = words[1:]
	}
	if len(words) > 0 && pathInDoc.MatchString(words[0]) {
		return words[0]
	}
	return code
}

func (s *Skill) add(gone Gone) {
	if !slices.ContainsFunc(s.Gone, func(other Gone) bool { return other.What == gone.What }) {
		s.Gone = append(s.Gone, gone)
	}
}

// isGone is true when a link in the file of a skill leads to nothing. The folder can be a link itself, and
// then ".." is another folder in the text than on the disk.
func isGone(folder, link string) bool {
	for _, path := range []string{filepath.Join(folder, filepath.FromSlash(link)), folder + string(filepath.Separator) + filepath.FromSlash(link)} {
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			return false
		}
	}
	return true
}

// prose is the text of a skill with what its lines belong to.
type prose struct {
	// lines are without comments, and words also without code and the targets of links, at the same places.
	lines, words []string
	// first and end are the lines of the paragraph or of the point of a list that a line is in.
	first, end []int
	above      []string
	isHeading  []bool
}

// blanked puts spaces in the place of each match, so that all else stays where it is.
func blanked(text string, what *regexp.Regexp) string {
	return what.ReplaceAllStringFunc(text, func(found string) string { return strings.Repeat(" ", len(found)) })
}

func proseOf(lines []string, hidden []bool) *prose {
	n := len(lines)
	p := &prose{lines: make([]string, n), words: make([]string, n), first: make([]int, n), end: make([]int, n), above: make([]string, n), isHeading: make([]bool, n)}
	for i, line := range lines {
		if !hidden[i] {
			p.lines[i] = blanked(line, comment)
			p.words[i] = blanked(blanked(p.lines[i], inCode), linkTarget)
		}
	}
	title, lead := "", ""
	for i := 0; i < n; {
		if strings.TrimSpace(p.lines[i]) == "" {
			i++
			continue
		}
		end := i + 1
		if level, _ := headingAt(p.lines, i); level > 0 {
			title, lead, p.isHeading[i] = p.words[i], "", true
		} else {
			for end < n && strings.TrimSpace(p.lines[end]) != "" && !noText.MatchString(p.lines[end]) {
				end++
			}
		}
		isPoint := pointLine.MatchString(p.lines[i])
		if !isPoint {
			lead = ""
		}
		for j := i; j < end; j++ {
			p.first[j], p.end[j], p.above[j] = i, end, title+"\n"+lead
		}
		if last := strings.TrimRight(p.words[end-1], " "); !isPoint && strings.HasSuffix(last, ":") {
			lead = p.sentence(end-1, len(last), len(last))
		}
		i = end
	}
	return p
}

// sentence returns the words of the sentence that has this part of a line.
func (p *prose) sentence(i, from, to int) string {
	before := p.words[i][max(0, from-nearText):from]
	for j := i - 1; j >= p.first[i] && len(before) < nearText; j-- {
		before = p.words[j][max(0, len(p.words[j])-nearText):] + "\n" + before
	}
	if ends := sentenceEnd.FindAllStringIndex(before, -1); ends != nil {
		before = before[ends[len(ends)-1][1]:]
	}
	after := p.words[i][to:min(len(p.words[i]), to+nearText)]
	for j := i + 1; j < p.end[i] && len(after) < nearText; j++ {
		after += "\n" + p.words[j][:min(len(p.words[j]), nearText)]
	}
	if end := sentenceEnd.FindStringIndex(after); end != nil {
		after = after[:end[1]]
	}
	return before + " " + after
}

// partsOf returns the code of a text, in its sentences and in its blocks, and its links.
func partsOf(text string) (codes, links []codeLine) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	hidden, isComment := hiddenBy(lines)
	start := 0
	if lines[0] == "---" {
		start = slices.Index(lines[1:], "---") + 2
	}
	p := proseOf(lines, hidden)
	last := -1 // The line of text before.
	hasLeft := false
	for i := start; i < len(lines); i++ {
		if m := fence.FindStringSubmatch(lines[i]); len(m) > 2 && hidden[i] && !isComment[i] {
			end := i + 1
			for end < len(lines) && hidden[end] && !isFenceEnd(lines[end], m[1]) {
				end++
			}
			var near codeLine
			if last >= 0 {
				near = codeLine{about: p.sentence(last, len(strings.TrimRight(p.words[last], " ")), len(p.words[last])), above: p.above[last]}
			}
			if isShell := shellCode.MatchString(m[2]); isShell || strings.TrimSpace(m[2]) == "" {
				codes = append(codes, blockOf(lines[i+1:min(end, len(lines))], i+2, isShell, &hasLeft, &near)...)
			}
			i = end
			continue
		}
		if strings.TrimSpace(p.lines[i]) == "" {
			continue
		}
		last, hasLeft = i, hasLeft && !p.isHeading[i]
		inLine := inCode.FindAllStringSubmatchIndex(p.lines[i], -1)
		for _, at := range inLine {
			hasLeft = hasLeft || leaves.MatchString(p.lines[i][at[2]:at[3]])
		}
		for _, at := range inLine {
			codes = append(codes, codeLine{
				text: strings.TrimSpace(p.lines[i][at[2]:at[3]]), about: p.sentence(i, at[0], at[1]), above: p.above[i], number: i + 1, isHere: !hasLeft,
			})
		}
		for _, at := range docLink.FindAllStringSubmatchIndex(blanked(p.lines[i], inCode), -1) {
			if link := p.lines[i][at[2]:at[3]]; !strings.HasPrefix(link, "/") {
				links = append(links, codeLine{text: link, about: p.sentence(i, at[0], at[1]), above: p.above[i], number: i + 1})
			}
		}
	}
	return codes, links
}

func isFenceEnd(line, open string) bool {
	m := fence.FindStringSubmatch(line)
	return len(m) > 2 && strings.HasPrefix(m[1], open) && strings.TrimSpace(m[2]) == ""
}

// blockOf returns the commands of a block of code. Without a language it can be any text, such as the
// words of a prompt, so only a line that starts like in a terminal is sure to be a command. near has the
// text before the block.
func blockOf(lines []string, first int, isShell bool, hasLeft *bool, near *codeLine) (codes []codeLine) {
	note := ""
	for i := 0; i < len(lines); i++ {
		number := first + i
		code := strings.TrimSpace(lines[i])
		for strings.HasSuffix(code, `\`) && i+1 < len(lines) {
			i++
			code = strings.TrimSpace(strings.TrimSuffix(code, `\`)) + " " + strings.TrimSpace(lines[i])
		}
		if m := heredoc.FindStringSubmatch(code); m != nil && isShell {
			for i++; i < len(lines) && strings.TrimSpace(lines[i]) != m[1]; {
				i++
			}
			continue
		}
		code, inTerminal := strings.CutPrefix(code, "$ ")
		if strings.HasPrefix(code, "#") {
			note = code
			continue
		}
		code, behind, _ := strings.Cut(code, " #")
		if code = strings.TrimSpace(code); code == "" {
			note = ""
			continue
		}
		if quote := openQuote(code, 0); quote != 0 && isShell { // The next lines are text.
			for i++; i < len(lines) && openQuote(lines[i], quote) != 0; {
				i++
			}
			continue
		}
		*hasLeft = *hasLeft || leaves.MatchString(code)
		if isShell || inTerminal || isWord.MatchString(strings.Fields(code)[0]) {
			codes = append(codes, codeLine{
				text: code, about: near.about + " " + note + " " + behind, above: near.above, number: number, isHere: (isShell || inTerminal) && !*hasLeft,
			})
		}
	}
	return codes
}

// openQuote returns the quote that is open after a line of shell code, or 0. open is the one before it.
func openQuote(line string, open rune) rune {
	isEscaped := false
	for _, c := range line {
		switch {
		case isEscaped:
			isEscaped = false
		case c == '\\' && open != '\'':
			isEscaped = true
		case c == open:
			open = 0
		case open == 0 && (c == '"' || c == '\''):
			open = c
		}
	}
	return open
}
