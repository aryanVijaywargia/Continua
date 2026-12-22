package build

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/coding/shell"
)

const skillFile = "SKILL.md"

var (
	// skillFolder is a skill in a folder of skills. A repository can have such a file elsewhere.
	skillFolder = regexp.MustCompile(`(?:^|/)skills/(?:\.system/)?([\w.-]+)/SKILL\.md$`)
	// rooted is a path that does not depend on the folder of the command.
	rooted = regexp.MustCompile(`^(?:[/~$]|[A-Za-z]:/)`)
	braces = regexp.MustCompile(`^([^{}]*)\{([^{}]+)\}([^{}]*)$`)

	// powerShell is in a line that can be one of PowerShell, which the parser reads wrong.
	powerShell = regexp.MustCompile(`(?im)^\s*(?:\$\w+\s*=\s*)?[("]*(?:get-content|gc)\s|[;&|]\s*(?:get-content|gc)\s|\w\\[\w.-]+\\`)
	statements = regexp.MustCompile(`[;\n]|&&|\|\|`)
	noOutput   = regexp.MustCompile(`[\d*]?>\s*(?:\$null|&1)`)
	goesTo     = regexp.MustCompile(`(?i)^\s*(?:cd|chdir|sl|set-location|pushd|push-location)\s+(?:-(?:literal)?path\s+)?["']?([^"']+?)["']?\s*$`)
	prints     = regexp.MustCompile(`(?i)^\s*(?:\$\w+\s*=\s*)?[("]*(?:get-content|gc|cat|type)\s`)
	writes     = regexp.MustCompile(`(?i)>|\b(?:set-content|add-content|out-file|copy-item|tee-object|tee|invoke-expression|iex)\b`)
)

// SkillOf returns the name of the folder of a skill whose file this is, or "".
func SkillOf(file string) string {
	if name := skillFolder.FindStringSubmatch(slashed(file)); name != nil {
		return name[1]
	}
	return ""
}

// slashed returns a path of Windows as the other systems write it.
func slashed(file string) string { return strings.ReplaceAll(file, `\`, "/") }

// SkillFiles returns the files with the name of a skill's that a shell line prints. A model that
// reads the one of a skill starts to use it. A line that also changes the file is work on the
// skill. The folder is that in which the line runs, or "".
func SkillFiles(line, folder string) []string {
	if !strings.Contains(line, skillFile) {
		return nil
	}
	parsed := shell.Parse(line)
	var files, changed []string
	eachSkillFile(parsed.Commands, folder, func(c *shell.Command, word, file string) {
		isPrinted := strings.EqualFold(c.Program, "get-content") || strings.EqualFold(c.Program, "gc")
		if !isPrinted && !slices.Contains(changed, file) && parsed.Changes(word) {
			changed = append(changed, file)
		}
	})
	add := func(file string) {
		if !slices.Contains(files, file) && !slices.Contains(changed, file) {
			files = append(files, file)
		}
	}
	eachSkillFile(parsed.Reading(), folder, func(c *shell.Command, _, file string) {
		if printsFiles(c) {
			add(file)
		}
	})
	// A line of a Unix shell can look like one of PowerShell, so this only adds to the others.
	if powerShell.MatchString(line) && !strings.Contains(line, "<<") {
		for _, file := range windowsSkillFiles(line, folder) {
			add(file)
		}
	}
	return files
}

// maxSkillFiles is how many files of skills one line can print. More are no work of a model.
const maxSkillFiles = 64

// eachSkillFile calls do with each word of a command that names a file of a skill, and with its
// whole path.
func eachSkillFile(commands []shell.Command, folder string, do func(c *shell.Command, word, file string)) {
	found := 0
	for i := range commands {
		c := &commands[i]
		if (c.Program == "cd" || c.Program == "pushd") && len(c.Args) > 0 {
			folder = inFolder(c.Args[len(c.Args)-1], folder)
			continue
		}
		for _, word := range c.Args {
			if !strings.HasSuffix(word, skillFile) {
				continue
			}
			for _, file := range expand(word) {
				found++
				if found > maxSkillFiles {
					return
				}
				do(c, word, inFolder(file, folder))
			}
		}
	}
}

// expand returns the paths of a word such as skills/{a,b}/SKILL.md.
func expand(word string) []string {
	parts := braces.FindStringSubmatch(word)
	if parts == nil {
		return []string{word}
	}
	names := strings.Split(parts[2], ",")
	for i, name := range names {
		names[i] = parts[1] + name + parts[3]
	}
	return names
}

func inFolder(file, folder string) string {
	file = slashed(file)
	if folder == "" || rooted.MatchString(file) {
		return file
	}
	return path.Join(slashed(folder), file)
}

// printsFiles is true for a command that prints the text of its files, and not only the lines
// that it looks for.
func printsFiles(c *shell.Command) bool {
	switch c.Program {
	case "cat", "sed", "head", "tail", "nl", "bat", "less":
		return true
	case "awk":
		return !slices.ContainsFunc(c.Args, func(arg string) bool {
			return strings.HasPrefix(strings.TrimSpace(arg), "/") && !strings.HasSuffix(arg, skillFile)
		})
	case "rg", "grep":
		return slices.ContainsFunc(c.Args, func(arg string) bool { return slices.Contains([]string{"", ".", ".*", "^"}, arg) })
	}
	return false
}

// windowsSkillFiles is SkillFiles for a line of PowerShell.
func windowsSkillFiles(line, folder string) (files []string) {
	for _, statement := range statements.Split(noOutput.ReplaceAllString(line, ""), -1) {
		if to := goesTo.FindStringSubmatch(statement); to != nil {
			folder = inFolder(to[1], folder)
			continue
		}
		if !prints.MatchString(statement) || writes.MatchString(statement) {
			continue
		}
		for _, word := range strings.FieldsFunc(statement, func(r rune) bool { return strings.ContainsRune(" \t\r\"',|()", r) }) {
			if file := inFolder(strings.TrimPrefix(slashed(word), "./"), folder); strings.HasSuffix(word, skillFile) && len(files) < maxSkillFiles && !slices.Contains(files, file) {
				files = append(files, file)
			}
		}
	}
	return files
}
