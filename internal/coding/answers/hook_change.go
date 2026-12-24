package answers

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/skilltest"
)

var (
	// wordOfCommand finds one word of a command, of which parts can be in quotes, and partOfWord what can be a path in it.
	wordOfCommand = regexp.MustCompile(`(?:"[^"]*"|'[^']*'|[^\s"'])+`)
	partOfWord    = regexp.MustCompile("[^\\s\"'`=;,|&()<>{}\\[\\]]+")
	projectFolder = regexp.MustCompile(`\$\(git rev-parse --show-toplevel\)|\$CLAUDE_PROJECT_DIR\b|\$\{CLAUDE_PROJECT_DIR(?::[^}]*)?\}`)
	homeVariable  = regexp.MustCompile(`\$HOME\b|\$\{HOME\}`)
	// interpreter is a program that an update of the computer can change, and not the hook.
	interpreter = regexp.MustCompile(`^(env|(ba|da|z)?sh|python[\d.]*|node|deno|bun|npx|uv|uvx|ruby|perl|php)$`)
	// hookProgram is the name of a program, and hookPart that of a file that one can load.
	hookProgram = regexp.MustCompile(`^(?:[^.]+|.*\.(?:[cm]?[jt]sx?|py|sh|bash|zsh|fish|rb|pl|php|lua|go))$`)
	hookPart    = regexp.MustCompile(`\.(?:[cm]?[jt]sx?|py|sh|bash|zsh|fish|rb|pl|php|lua|go|json|ya?ml|toml|txt)$`)
	settings    = regexp.MustCompile(`^settings(?:\..*)?\.json$`)
	// moduleOfPython names a file with points for the slashes.
	moduleOfPython = regexp.MustCompile(`(?m)^\s*(?:from|import)\s+([\w.]+)`)
	// partEnds are tried for a part that is named without its end.
	partEnds = []string{".ts", ".js", ".mjs", ".cjs", ".py", ".sh", "/index.ts", "/index.js"}

	lineEnd = regexp.MustCompile(`\\[nrt]`)
	oneWord = regexp.MustCompile(`[\p{L}\p{N}]+`)
)

const (
	// A hook is a small program, with few parts. maxHookLooks ends the search in one that names half of the disk.
	maxHookSize, maxHookFiles, maxHookLooks = 1 << 20, 40, 5000
	// inRow is how many words in a row are more than a chance, and fewWords too few to tell a message by them.
	inRow, fewWords = 3, 4
)

// hookChange says that the hook is newer than the last time that it blocked something, and does not have the words that
// it said then, or is "". Git also writes files anew. Then the suggestion only waits for the next time. A message often
// does not name its hook: then nothing is said unless all hooks that can have said it are read. places can be nil.
func hookChange(h *coding.Habit, places *agentsetup.Places) string {
	home := ""
	if places != nil {
		home = places.Home
	}
	if home == "" {
		home, _ = os.UserHomeDir() // Without one, no path begins with it.
	}
	project, commands, isNamed := h.Repository.Path, []string{h.HookCommand}, h.HookCommand != ""
	if !isNamed {
		if h.Agent != agentlog.ClaudeCode || places == nil || errorOfHook.MatchString(h.HookSays) {
			return ""
		}
		var areAll bool
		if commands, areAll = agentsetup.ShellHooks(places, project); !areAll {
			return ""
		}
	}
	texts := hookTexts{left: maxHookSize, project: project}
	isNewer := false
	for _, command := range commands {
		isRead := false
		for _, path := range programsOf(command, project, home) {
			if texts.read(path) {
				isRead = true
				isNewer = isNewer || texts.last.After(h.LastSeen)
			}
		}
		if !isRead && !isNamed {
			return ""
		}
	}
	if !isNewer {
		return ""
	}
	texts.follow()
	still, isKnown := stillSays(h, append(texts.found, commands...)) // One can have its words in the command itself.
	switch {
	case isNamed && (!isKnown || !texts.isCut && !still):
		return " The hook was changed after that, so this may be over."
	case !isNamed && isKnown && !texts.isCut && !still:
		return " A hook was changed after that, and none says this now, so it may be over."
	}
	return ""
}

// programsOf are the paths in a command that can be the program of a hook.
func programsOf(command, project, home string) (paths []string) {
	command = homeVariable.ReplaceAllLiteralString(projectFolder.ReplaceAllLiteralString(command, project), home)
	names := wordOfCommand.FindAllString(command, -1)
	for i, name := range names {
		names[i] = strings.NewReplacer(`"`, "", `'`, "").Replace(name)
	}
	for _, name := range append(names, partOfWord.FindAllString(command, -1)...) {
		if rest, ok := strings.CutPrefix(name, "~/"); ok {
			name = filepath.Join(home, rest)
		}
		if !filepath.IsAbs(name) {
			if project == "" {
				continue
			}
			name = filepath.Join(project, name)
		}
		base := filepath.Base(name)
		if hookProgram.MatchString(base) && !interpreter.MatchString(base) && !slices.Contains(paths, name) {
			paths = append(paths, name)
		}
	}
	return paths
}

// hookTexts are the texts of hooks and of their parts.
type hookTexts struct {
	project      string
	paths, found []string
	// last is when the last one that was read was changed.
	last time.Time
	// left is how much can still be read. isCut is true when something was not.
	left  int64
	looks int
	isCut bool
}

// read adds the text of an ordinary small file. It reports false when nobody can see there what the hook says, such as in
// a compiled program.
func (t *hookTexts) read(path string) bool {
	t.looks++
	if t.looks > maxHookLooks {
		t.isCut = true
		return false
	}
	place, err := filepath.EvalSymlinks(path)
	if err != nil || skilltest.IsSecret(path) || skilltest.IsSecret(place) {
		return false
	}
	info, err := os.Stat(place)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if slices.Contains(t.paths, place) {
		t.last = info.ModTime()
		return true
	}
	if info.Size() > t.left || len(t.paths) >= maxHookFiles {
		t.isCut = true
		return false
	}
	file, err := os.Open(place) //nolint:gosec // G304: a file of a hook that the user has.
	if err != nil {
		return false
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, t.left))
	if err != nil || bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	t.left -= int64(len(data))
	t.paths, t.found, t.last = append(t.paths, place), append(t.found, string(data)), info.ModTime()
	return true
}

// follow reads the parts that the programs name, and the parts of these. It does not look for others beside them: there
// can be old copies.
func (t *hookTexts) follow() {
	for i := 0; i < len(t.found) && !t.isCut; i++ {
		var names []string
		for _, name := range partOfWord.FindAllString(t.found[i], -1) {
			isHere := strings.HasPrefix(name, "./") || strings.HasPrefix(name, "../")
			switch base := filepath.Base(name); {
			case hookPart.MatchString(base) && !settings.MatchString(base):
				names = append(names, name)
			case isHere:
				for _, end := range partEnds {
					names = append(names, name+end)
				}
			}
		}
		for _, m := range moduleOfPython.FindAllStringSubmatch(t.found[i], -1) {
			names = append(names, strings.ReplaceAll(m[1], ".", "/")+".py")
		}
		for _, name := range names {
			if filepath.IsAbs(name) {
				t.read(name) // It can also be the end of a path that begins with a variable.
			}
			t.read(filepath.Join(filepath.Dir(t.paths[i]), name))
			if t.project != "" {
				t.read(filepath.Join(t.project, name))
			}
		}
	}
}

// stillSays reports whether one of the texts has most of what the hook said. isKnown is false for a message with too few
// words of its own. The parts of it that are also in the blocked command do not count, because many hooks repeat it.
func stillSays(h *coding.Habit, texts []string) (still, isKnown bool) {
	blocked, all := wordsIn(h.Last), wordsIn(strings.Join(texts, "\n"))
	count, found := 0, 0
	for _, part := range h.HookWords() {
		words := oneWord.FindAllString(strings.ToLower(part), -1)
		isRepeated, isThere := inRowOf(words, blocked), inRowOf(words, all)
		for i := range words {
			if len(words) < inRow || isRepeated[i] {
				continue
			}
			count++
			if isThere[i] {
				found++
			}
		}
	}
	return 2*found >= count, count >= fewWords
}

// wordsIn returns the words of a text with one space around each, without the signs with which a program breaks a line.
func wordsIn(text string) string {
	return " " + strings.Join(oneWord.FindAllString(strings.ToLower(lineEnd.ReplaceAllString(text, " ")), -1), " ") + " "
}

// inRowOf says for each word if it stands in the text with its neighbours.
func inRowOf(words []string, text string) []bool {
	found := make([]bool, len(words))
	for i := range max(0, len(words)-inRow+1) {
		if strings.Contains(text, " "+strings.Join(words[i:i+inRow], " ")+" ") {
			for at := range inRow {
				found[i+at] = true
			}
		}
	}
	return found
}
