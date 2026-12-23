package agentsetup

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/continua-ai/continua/internal/agentlog"
)

// Skill is what the file of a skill says.
type Skill struct {
	// Description has all that the agent sees of it before it opens the skill.
	Description string
	// OnlyUser is true when the agent may not open it itself.
	OnlyUser bool
	// OnlyName is true when a setting of the user takes the description out of the list.
	OnlyName bool
	// Commands has the lines of code that it says to run, each one time. Only ReadSkills finds them.
	Commands []Command
	// Gone has what it names and what is not there any more. Only ReadSkills finds it.
	Gone []Gone

	text string
}

// Command is a line of code in a skill.
type Command struct {
	Text string
	// IsThere is true when the project has the target or the script that the line starts.
	IsThere bool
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
	docLink = regexp.MustCompile(`\]\(([\w./-]+\.\w+)(?:#[\w-]*)?\)`)
	// shellCode is what stands after the fence of shell code.
	shellCode = regexp.MustCompile(`^\s*(?:ba?sh|sh|shell|zsh|console|terminal|shell-session)\b`)
	// holder is in a command that has to be filled in first, or in a path that is no real one.
	holder = regexp.MustCompile(`<[^>]*>|\{|\.\.\.|…|\[|\$|(?:^|\s)[A-Z][A-Z_]+(?:\s|$)|(?i:\b(?:your|my|foo|bar|xxx|path/to)\b)|(?i:(?:^|[\s/])(?:target|script|name|title|file|example)(?:\.\w+)?(?:\s|$))`)
	isWord = regexp.MustCompile(`^[a-z][\w.-]*$`)
	// warned is in a text that says not to run something, or what to do when it fails.
	warned      = regexp.MustCompile(`(?i)\b(never|not|don['’]t|doesn['’]t|avoid|wrong|bad|broken|forbidden|fail(s|ed|ure)?|removed|deleted|gone|no longer|deprecated|legacy|old|instead|(an)?other (repo(sitory)?|project|folder))\b`)
	sentenceEnd = regexp.MustCompile(`[.!?]\s`)
	// heredoc starts a text inside of shell code, up to a line with its word.
	heredoc = regexp.MustCompile(`<<-?\s*["']?(\w+)["']?`)
	// leaves is a command after which the next ones run in another place.
	leaves = regexp.MustCompile(`^(?:cd|pushd)\s|(?:&&|;)\s*(?:cd|pushd)\s`)
	// skillFolder starts a path to a file that a skill brings.
	skillFolder = regexp.MustCompile(`^(?:\./)?(?:references?|scripts?|assets|templates|examples|resources)/`)
)

// codeLine is a line of code or a link in a skill, and what the text around it says.
type codeLine struct {
	text string
	// about is the same line without its code, and around has the heading and the whole sentence.
	about, around string
	number        int
	// isHere is true for a command that runs in the folder of the project, as far as the text says.
	isHere bool
}

// isWarned is true when the text can say that the code does not work, or not to use it.
func (c *codeLine) isWarned() bool { return warned.MatchString(c.about + "\n" + c.around) }

// checkSkills looks in the text of each skill for commands, and for what it names and what is gone.
func (r *reader) checkSkills() {
	trees, asked := map[string]*files{}, map[string]int{}
	treeOf := func(project string) *files {
		if trees[project] == nil {
			trees[project] = r.filesOf(project)
		}
		return trees[project]
	}
	for i := range r.Items {
		item := &r.Items[i]
		if item.Kind != agentlog.Skill || item.IsOff {
			continue
		}
		codes, links := partsOf(item.Skill.text)
		folder := filepath.Dir(item.File)
		for j := range links {
			link := &links[j]
			if !isGone(folder, link.text) || aboutGone.MatchString(link.about) || link.isWarned() || holder.MatchString(link.text) {
				continue
			}
			// Without a project, it can be a file that each project has.
			if item.Project == "" && !skillFolder.MatchString(link.text) || item.Project != "" && treeOf(item.Project).has(link.text) {
				continue
			}
			item.Skill.add(Gone{What: link.text, Line: link.number, InSkill: true})
		}
		for j := range codes {
			code := &codes[j]
			// Nothing says in which project the commands of a skill of the user should run.
			if item.Project == "" || !code.isHere || aboutGone.MatchString(code.about) || code.isWarned() || holder.MatchString(code.text) {
				continue
			}
			if start := startsWith(code.text); canBeGone(start) {
				count := asked[item.Project]
				if what := r.goneIn(treeOf(item.Project), start, folder, &count); what != "" {
					item.Skill.add(Gone{What: what, Line: code.number})
				}
				asked[item.Project] = count
			}
		}
		for _, text := range commandsIn(codes) {
			command := Command{Text: text}
			if start := startsWith(text); item.Project != "" && canBeGone(start) {
				command.IsThere = treeOf(item.Project).starts(start)
			}
			item.Skill.Commands = append(item.Skill.Commands, command)
		}
	}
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

// partsOf returns the code of a text, in its sentences and in its blocks, and its links.
func partsOf(text string) (codes, links []codeLine) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	hidden := hiddenIn(lines)
	matter := 0
	if lines[0] == "---" {
		matter = slices.Index(lines[1:], "---") + 1
	}
	around := aroundLines(lines, hidden)
	last := 0 // The line of text before.
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		switch m := fence.FindStringSubmatch(line); {
		case i <= matter && matter > 0:
		case m != nil && hidden[i]:
			end := i + 1
			for end < len(lines) && hidden[end] && !isFenceEnd(lines[end], m[1]) {
				end++
			}
			if isShell := shellCode.MatchString(m[2]); isShell || strings.TrimSpace(m[2]) == "" {
				codes = append(codes, blockOf(lines[i+1:min(end, len(lines))], i+2, isShell, inCode.ReplaceAllString(lines[last], ""), around[last])...)
			}
			i = end
		case hidden[i] || strings.TrimSpace(line) == "":
		default:
			last = i
			about := inCode.ReplaceAllString(line, "")
			inLine := inCode.FindAllStringSubmatch(line, -1)
			isHere := !slices.ContainsFunc(inLine, func(code []string) bool { return leaves.MatchString(code[1]) })
			for _, code := range inLine {
				codes = append(codes, codeLine{text: strings.TrimSpace(code[1]), about: about, around: around[i], number: i + 1, isHere: isHere})
			}
			for _, link := range docLink.FindAllStringSubmatch(about, -1) {
				if !strings.HasPrefix(link[1], "/") {
					links = append(links, codeLine{text: link[1], about: about, around: around[i], number: i + 1})
				}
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
// words of a prompt, so only a line that starts like in a terminal is sure to be a command.
func blockOf(lines []string, first int, isShell bool, about, around string) (codes []codeLine) {
	hasLeft, comment := false, ""
	for i := 0; i < len(lines); i++ {
		number := first + i
		code := strings.TrimSpace(lines[i])
		for strings.HasSuffix(code, `\`) && i+1 < len(lines) {
			i++
			code = strings.TrimSpace(strings.TrimSuffix(code, `\`)) + " " + strings.TrimSpace(lines[i])
		}
		if m := heredoc.FindStringSubmatch(code); m != nil && isShell {
			for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != m[1] {
				i++
			}
			i++
			continue
		}
		code, inTerminal := strings.CutPrefix(code, "$ ")
		if strings.HasPrefix(code, "#") {
			comment = code
			continue
		}
		code, behind, _ := strings.Cut(code, " #")
		if code = strings.TrimSpace(code); code == "" {
			comment = ""
			continue
		}
		hasLeft = hasLeft || leaves.MatchString(code)
		if isShell || inTerminal || isWord.MatchString(strings.Fields(code)[0]) {
			codes = append(codes, codeLine{
				text: code, about: about + " " + comment + " " + behind, around: around, number: number, isHere: (isShell || inTerminal) && !hasLeft,
			})
		}
	}
	return codes
}

// sentencesAt returns the sentences of a paragraph that a line of it has a part of.
func sentencesAt(lines []string, at int) string {
	first, last := at, at
	for first > 0 && !strings.ContainsAny(lines[first-1][max(0, len(lines[first-1])-1):], ".!?") {
		first--
	}
	for last < len(lines)-1 && !strings.ContainsAny(lines[last][max(0, len(lines[last])-1):], ".!?") {
		last++
	}
	text := ""
	if first < at { // Only the end of what is before belongs to it.
		before := strings.Join(lines[first:at], "\n")
		if ends := sentenceEnd.FindAllStringIndex(before, -1); ends != nil {
			before = before[ends[len(ends)-1][1]:]
		}
		text = before + "\n"
	}
	after := strings.Join(lines[at+1:last+1], "\n")
	if end := sentenceEnd.FindStringIndex(after); end != nil {
		after = after[:end[1]]
	}
	return text + lines[at] + "\n" + after
}

// aroundLines returns for each line of text its heading, its sentences, and the sentence that starts the
// list that it is in.
func aroundLines(lines []string, hidden []bool) []string {
	around := make([]string, len(lines))
	title, lead := "", ""
	for i := 0; i < len(lines); {
		if hidden[i] || strings.TrimSpace(lines[i]) == "" {
			i++
			continue
		}
		if level, text := headingAt(lines, i); level > 0 {
			title, lead, around[i] = text, "", text
			i++
			continue
		}
		end := i + 1
		for end < len(lines) && !hidden[end] && strings.TrimSpace(lines[end]) != "" && !noText.MatchString(lines[end]) {
			end++
		}
		texts := make([]string, end-i)
		for j := range texts {
			texts[j] = inCode.ReplaceAllString(strings.TrimSpace(lines[i+j]), "")
		}
		isPoint := pointLine.MatchString(lines[i])
		if !isPoint {
			lead = ""
		}
		for j := i; j < end; j++ {
			around[j] = strings.Join([]string{title, lead, sentencesAt(texts, j-i)}, "\n")
		}
		if !isPoint && strings.HasSuffix(texts[len(texts)-1], ":") {
			lead = sentencesAt(texts, len(texts)-1)
		}
		i = end
	}
	return around
}
