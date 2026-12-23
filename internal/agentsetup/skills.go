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
	// Commands has the lines of shell code in it, each one time. Only ReadSkills finds them.
	Commands []string
	// Gone has what it names and what is not there any more. Only ReadSkills finds it.
	Gone []Gone

	text string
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
	// shellCode is what stands after the fence of shell code. Many have nothing there.
	shellCode = regexp.MustCompile(`^\s*(?:|ba?sh|sh|shell|zsh|console|terminal|shell-session)\s*$`)
	// holder is in a command that has to be filled in first, or in a path that is no real one.
	holder = regexp.MustCompile(`<[^>]*>|\{|\.\.\.|…|\[|\$|(?i)\b(?:your|my|foo|bar|xxx|path/to)\b`)
	isWord = regexp.MustCompile(`^[a-z][\w.-]*$`)
)

// codeLine is a line of code in a skill, and what the text around it says.
type codeLine struct {
	text, about string
	number      int
}

// checkSkills looks in the text of each skill for commands, and for what it names and what is gone.
func (r *reader) checkSkills() {
	trees, asked := map[string]*files{}, map[string]int{}
	for i := range r.Items {
		item := &r.Items[i]
		if item.Kind != agentlog.Skill || item.IsOff {
			continue
		}
		codes, links := partsOf(item.Skill.text)
		for _, code := range codes {
			if words := strings.Fields(code.text); len(words) > 1 && isWord.MatchString(words[0]) && !holder.MatchString(code.text) &&
				!slices.Contains(item.Skill.Commands, code.text) {
				item.Skill.Commands = append(item.Skill.Commands, code.text)
			}
		}
		folder := filepath.Dir(item.File)
		for _, link := range links {
			if !isGone(filepath.Join(folder, filepath.FromSlash(link.text))) || aboutGone.MatchString(link.about) || holder.MatchString(link.text) ||
				item.Project != "" && !isGone(filepath.Join(item.Project, filepath.FromSlash(link.text))) {
				continue
			}
			item.Skill.add(Gone{What: link.text, Line: link.number, InSkill: true})
		}
		if item.Project == "" {
			continue // Nothing says in which project its commands should run.
		}
		if trees[item.Project] == nil {
			trees[item.Project] = r.filesOf(item.Project)
		}
		for _, code := range codes {
			if aboutGone.MatchString(code.about) || holder.MatchString(code.text) {
				continue
			}
			count := asked[item.Project]
			if what := r.goneIn(trees[item.Project], startsWith(code.text), folder, &count); what != "" {
				item.Skill.add(Gone{What: what, Line: code.number})
			}
			asked[item.Project] = count
		}
	}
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

func isGone(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// partsOf returns the code of a text, in its sentences and in its blocks, and its links.
func partsOf(text string) (codes, links []codeLine) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	hidden := hiddenIn(lines)
	matter := 0
	if lines[0] == "---" {
		matter = slices.Index(lines[1:], "---") + 1
	}
	before := ""
	open, isShell := "", false
	for i, line := range lines {
		if i <= matter && matter > 0 {
			continue
		}
		if m := fence.FindStringSubmatch(line); len(m) > 2 && (open == "" || strings.HasPrefix(m[1], open)) {
			if open != "" {
				open = ""
			} else {
				open, isShell = m[1], shellCode.MatchString(m[2])
			}
			continue
		}
		switch {
		case open != "":
			code := strings.TrimPrefix(strings.TrimSpace(line), "$ ")
			code, comment, _ := strings.Cut(code, " #")
			if code = strings.TrimSpace(code); isShell && code != "" && !strings.HasPrefix(code, "#") && !strings.HasSuffix(code, `\`) {
				codes = append(codes, codeLine{text: code, about: before + " " + comment, number: i + 1})
			}
		case hidden[i] || strings.TrimSpace(line) == "":
		default:
			before = inCode.ReplaceAllString(line, "")
			for _, code := range inCode.FindAllStringSubmatch(line, -1) {
				codes = append(codes, codeLine{text: strings.TrimSpace(code[1]), about: before, number: i + 1})
			}
			for _, link := range docLink.FindAllStringSubmatch(before, -1) {
				if !strings.HasPrefix(link[1], "/") {
					links = append(links, codeLine{text: link[1], about: before, number: i + 1})
				}
			}
		}
	}
	return codes, links
}
