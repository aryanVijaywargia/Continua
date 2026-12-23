package agentsetup

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/continua-ai/continua/internal/agentlog"
)

// loaders are the texts of one place, a project or the folder of the user, that can bring a skill or a
// server into a session of Claude Code without a use that the history shows: a hook prints the text of a
// skill, a subagent starts with it, or the instructions import it.
type loaders struct {
	project string
	// programs has what the hooks run, and data the lists and texts that these can read.
	programs, data []string
	// imports has the instructions with the files that they import.
	imports []string
	// skills and servers are named in an entry of their own.
	skills, servers []string
	// paths are those into the folders of skills, in all these texts.
	paths []pathInSkill
	// loadsAll is true when a program reads skills without their names, or when isCut is: there was too much
	// to read, so that nobody knows what the hooks load.
	loadsAll, isCut bool
}

type pathInSkill struct {
	before, skill string
	isImport      bool
}

const (
	// A hook is a small program. These end the search in one that names half of the disk.
	maxHookFile, maxHookFiles, maxHookLooks = 1 << 20, 400, 20_000
	// maxHookSteps is how far a file can be from the entry: a script, its program, a part of it, and the
	// list that it reads.
	maxHookSteps = 5
	// maxSubfolders is how many folders beside a program can have the lists that it reads.
	maxSubfolders = 20
)

var (
	// variable is one of a shell. A path often begins with one.
	variable = regexp.MustCompile(`\$\{?\w+\}?|%\w+%|~`)
	inPath   = regexp.MustCompile(`[A-Za-z0-9_.@+/-]+`)
	// hookFile is the end of the name of a program, and of what one reads.
	hookFile = regexp.MustCompile(`\.(?:[cm]?[jt]sx?|py|sh|bash|zsh|fish|rb|pl|php|lua|ps1|go|json|ya?ml|toml|txt|md)$`)
	textFile = regexp.MustCompile(`\.(?:json|ya?ml|toml|txt|md)$`)
	// pythonImport names a file with points for the slashes.
	pythonImport = regexp.MustCompile(`(?m)^\s*(?:from|import)\s+([\w.]+)`)
	// inSkill is a path to a file of a skill, with the name of the skill in it.
	inSkill  = regexp.MustCompile(`([A-Za-z0-9_.@+/-]*)skills/+([A-Za-z0-9_.-]+)/`)
	oneSkill = regexp.MustCompile(`skills/+[A-Za-z0-9_.-]+/+SKILL\.md`)
	// eachSkill is a program that looks at the skills without their names.
	eachSkill = regexp.MustCompile(`skills["']?/+["']?\*`)
	skillsEnd = regexp.MustCompile(`[/"'\x60]skills/?(?:["'\x60)\s;]|$)`)
	listFiles = regexp.MustCompile(`(?i)\b(?:find|r?glob|list_?dir|read_?dir|iterdir|scandir|walk|ls|get-childitem|gci)(?:sync)?\b|["'\w}]/\*`)
	// redirect is where a shell writes, such as a log.
	redirect = regexp.MustCompile(`>>?\s*[^\s;|&]+`)
	// These start a program by another name than that of its file.
	packageScript = regexp.MustCompile(`\b(?:npm|pnpm|yarn|bun)\s+(?:run(?:-script)?\s+)?(?:-\S+\s+)*([\w:.-]+)`)
	pythonModule  = regexp.MustCompile(`\s-m\s+([\w.]+)`)
	makeTarget    = regexp.MustCompile(`\bmake\s+(?:-\S+\s+)*([\w.-]+)`)
	// skillsLine is the entry of a subagent whose other lines are no YAML.
	skillsLine = regexp.MustCompile(`(?m)^skills:[ \t]*(.*(?:\n[ \t]*-[ \t].*)*)`)
	// importLine is an import of the instructions.
	importLine = regexp.MustCompile(`(?m)(?:^|\s)@([^\s@]+)`)

	// notOfHooks are files of the project and of Claude Code, which name everything.
	notOfHooks = []string{"SKILL.md", "CLAUDE.md", "CLAUDE.local.md", "AGENTS.md", "README.md", "package.json", "package-lock.json", "pnpm-lock.yaml", "tsconfig.json", ".claude.json", "settings.json", "settings.local.json"}
	// hookEnds are tried when a program imports a file without its end, or with that of the built one.
	hookEnds = []string{".ts", ".js", ".mjs", ".cjs", ".tsx", ".py", ".sh", ".json", "/index.ts", "/index.js"}
)

// LoadsUnseen reports whether something can load the item without a use that a history shows. It rather says
// so too often: a hook that reads the files of skills without a name can load each of them. A program
// outside of the folders of the user and of the projects is not read.
func (s *Setup) LoadsUnseen(item *Item) bool {
	names := []string{item.Name}
	if item.Kind == agentlog.Skill {
		names = append(names, filepath.Base(filepath.Dir(item.File)))
	}
	return item.Agent == agentlog.ClaudeCode && slices.ContainsFunc(s.loaders, func(l loaders) bool {
		isHere := item.Project == "" || l.project == "" || item.Project == l.project
		return isHere && slices.ContainsFunc(names, func(name string) bool { return l.loadsItem(item.Kind, name) })
	})
}

func (l *loaders) loadsItem(kind agentlog.ExtensionKind, name string) bool {
	if kind == agentlog.MCPServer {
		return slices.ContainsFunc(l.servers, func(server string) bool { return ToolName(server) == ToolName(name) })
	}
	return l.loadsAll || l.names(name) || slices.ContainsFunc(l.paths, func(p pathInSkill) bool { return p.isImport && p.skill == name })
}

// loadsPart reports whether one of these can load a part of the plugin.
func (l *loaders) loadsPart(plugin *Plugin) bool {
	folder, _, _ := strings.Cut(plugin.Key, "@")
	for part := range plugin.parts {
		if l.isCut || l.names(plugin.Name+":"+part) || slices.ContainsFunc(l.paths, func(p pathInSkill) bool {
			return p.skill == part && (strings.Contains(p.before, "/"+folder+"/") || strings.Contains(p.before, "/"+plugin.Name+"/"))
		}) {
			return true
		}
	}
	return slices.ContainsFunc(l.servers, func(server string) bool { return IsOfPlugin(plugin.Name, agentlog.MCPServer, ToolName(server)) })
}

func (l *loaders) names(skill string) bool {
	has := func(text string) bool { return hasWord(text, skill) }
	return slices.Contains(l.skills, skill) || slices.ContainsFunc(l.programs, has) || slices.ContainsFunc(l.data, has)
}

// loadsEach reports whether a program reads the files of skills without their names.
func loadsEach(program string) bool {
	return eachSkill.MatchString(program) || strings.Contains(oneSkill.ReplaceAllString(program, ""), "SKILL.md") ||
		skillsEnd.MatchString(program) && listFiles.MatchString(program)
}

// hasWord reports whether the name is in the text and not only a part of a longer one.
func hasWord(text, name string) bool {
	isPart := func(at int) bool {
		return at >= 0 && at < len(text) && (text[at] == '-' || text[at] == '_' || text[at] >= '0' && text[at] <= '9' || text[at]|0x20 >= 'a' && text[at]|0x20 <= 'z')
	}
	for from := 0; name != ""; {
		at := strings.Index(text[from:], name)
		if at < 0 {
			return false
		}
		at += from
		if !isPart(at-1) && !isPart(at+len(name)) {
			return true
		}
		from = at + 1
	}
	return false
}

// readLoaders reads what the user and these projects have.
func (r *reader) readLoaders(projects []string) {
	folder := filepath.Clean(r.places.ClaudeFolder)
	home := filepath.Clean(cmp.Or(r.places.Home, filepath.Dir(folder)))
	managed := []string{r.places.ClaudeManaged}
	if r.places.ClaudeManaged != "" {
		more, _ := filepath.Glob(filepath.Join(filepath.Dir(r.places.ClaudeManaged), "managed-settings.d", "*.json"))
		managed = append(managed, more...)
	}
	user := loaders{}
	user.read(folder, append(managed, filepath.Join(folder, "settings.json"), filepath.Join(folder, "settings.local.json")),
		[]string{filepath.Join(folder, "CLAUDE.md")}, []string{home, folder}, projects, false)
	r.loaders = append(r.loaders, user)
	for _, project := range projects {
		folder, l := filepath.Join(project, ".claude"), loaders{project: project}
		l.read(folder, []string{filepath.Join(folder, "settings.json"), filepath.Join(folder, "settings.local.json")},
			[]string{filepath.Join(project, "CLAUDE.md"), filepath.Join(project, "CLAUDE.local.md"), filepath.Join(folder, "CLAUDE.md"), filepath.Join(project, "AGENTS.md")},
			[]string{home, project, folder}, nil, len(user.programs) > 0)
		r.loaders = append(r.loaders, l)
	}
}

// read reads the place with this folder of Claude Code. The roots, of which the first is the home of the
// user, are where its hooks can have files. A hook of the user runs in each project, so it can name the
// files of each, and read the lists beside the skills (hasOthers).
func (l *loaders) read(folder string, settings, instructions, roots, projects []string, hasOthers bool) {
	for _, file := range settings {
		var settings struct{ Hooks any }
		if json.Unmarshal(textAt(file), &settings) == nil {
			l.addHooks(settings.Hooks)
		}
	}
	for _, file := range filesIn(filepath.Join(folder, "agents"), isMarkdown) {
		var agent struct{ Skills, Hooks any }
		matter, _ := frontMatter(textAt(file))
		if yaml.Unmarshal(matter, &agent) != nil {
			if line := skillsLine.FindSubmatch(matter); line != nil {
				agent.Skills = strings.NewReplacer("\n", ",", "- ", " ", "[", "", "]", "").Replace(string(line[1]))
			}
		}
		for _, names := range textsIn(agent.Skills) { // A list, or one text with commas.
			for name := range strings.SplitSeq(names, ",") {
				l.skills = append(l.skills, strings.Trim(name, " \t\"'"))
			}
		}
		l.addHooks(agent.Hooks)
	}
	search := newFileSearch(roots, projects)
	for _, file := range slices.Concat(instructions, filesIn(filepath.Join(folder, "rules"), isMarkdown)) {
		search.imports(file, maxHookSteps)
	}
	l.imports = search.found
	if len(l.programs) > 0 || hasOthers {
		search = newFileSearch(roots, projects)
		search.hooks(folder, l.programs)
		l.isCut = search.isCut
		for i, text := range search.found {
			if textFile.MatchString(search.names[i]) {
				l.data = append(l.data, text)
			} else {
				l.programs = append(l.programs, text)
			}
		}
	}
	l.loadsAll = l.isCut || slices.ContainsFunc(l.programs, loadsEach)
	for i, text := range slices.Concat(l.imports, l.programs, l.data) {
		for _, m := range inSkill.FindAllStringSubmatch(text, -1) {
			l.paths = append(l.paths, pathInSkill{m[1], m[2], i < len(l.imports)})
		}
	}
}

// addHooks adds what runs, and not for which tools: a hook that guards a server does not use it.
func (l *loaders) addHooks(hooks any) {
	events, _ := hooks.(map[string]any)
	for _, event := range sortedKeys(events) {
		groups, _ := events[event].([]any)
		for _, group := range groups {
			group, _ := group.(map[string]any)
			entries, _ := group["hooks"].([]any)
			for _, entry := range entries {
				entry, _ := entry.(map[string]any)
				if server, ok := entry["server"].(string); ok {
					l.servers = append(l.servers, server)
				}
				for _, key := range []string{"command", "args", "prompt", "input"} {
					l.programs = append(l.programs, textsIn(entry[key])...)
				}
			}
		}
	}
}

// textsIn returns each text in a value of JSON or YAML.
func textsIn(value any) (texts []string) {
	switch value := value.(type) {
	case string:
		return []string{value}
	case []any:
		for _, one := range value {
			texts = append(texts, textsIn(one)...)
		}
	case map[string]any:
		for _, key := range sortedKeys(value) {
			texts = append(texts, textsIn(value[key])...)
		}
	}
	return texts
}

func isMarkdown(path string) bool { return filepath.Ext(path) == ".md" }

// filesIn returns the files of a kind below a folder, which can be a link: one more than maxHookFiles at most.
func filesIn(folder string, isOne func(path string) bool) (files []string) {
	at, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return nil
	}
	visited := 0
	_ = filepath.WalkDir(at, func(path string, entry fs.DirEntry, err error) error {
		visited++
		switch {
		case err != nil: // What cannot be read has nothing in it.
		case entry.IsDir() && path != at && (strings.HasPrefix(entry.Name(), ".") || entry.Name() == "node_modules" || entry.Name() == "venv"):
			return fs.SkipDir
		case !entry.IsDir() && isOne(path):
			files = append(files, path)
		}
		if len(files) > maxHookFiles || visited > maxHookLooks {
			return fs.SkipAll
		}
		return nil
	})
	return files
}

// fileSearch follows the files that a text names. It reads only files below its roots, and looks at the
// disk only so many times.
type fileSearch struct {
	// roots are the folders in which a path can begin, and projects those for the path of an entry. inside
	// has all of them without links.
	roots, projects, inside []string
	done                    map[string]bool
	looks                   int
	isCut                   bool
	// names and found are the files and their texts.
	names, found []string
}

func newFileSearch(roots, projects []string) *fileSearch {
	s := &fileSearch{roots: roots, projects: projects, done: map[string]bool{}}
	for _, root := range slices.Concat(roots, projects) {
		if at, err := filepath.EvalSymlinks(root); err == nil {
			s.inside = append(s.inside, at)
		}
	}
	return s
}

// read returns the text of a file, once.
func (s *fileSearch) read(path string) (text string, isNew bool) {
	if s.isCut || s.done[path] {
		return "", false
	}
	s.looks++
	if s.looks > maxHookLooks {
		s.isCut = true
		return "", false
	}
	s.done[path] = true
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	at, err := filepath.EvalSymlinks(path)
	if err != nil || !slices.ContainsFunc(s.inside, func(root string) bool { return strings.HasPrefix(at, root+string(filepath.Separator)) }) {
		return "", false
	}
	data := textAt(at)
	if data == nil || bytes.IndexByte(data[:min(len(data), 8<<10)], 0) >= 0 { // Such as a sound.
		return "", false
	}
	if len(data) > maxHookFile && textFile.MatchString(at) { // A log or a lock file, and no list of skills.
		return "", false
	}
	if len(data) > maxHookFile || len(s.found) >= maxHookFiles {
		s.isCut = true
		return "", false
	}
	s.names, s.found = append(s.names, at), append(s.found, string(data))
	return string(data), true
}

// imports reads instructions with the files that they import.
func (s *fileSearch) imports(file string, steps int) {
	text, isNew := s.read(file)
	if !isNew || steps == 0 {
		return
	}
	for _, m := range importLine.FindAllStringSubmatch(text, -1) {
		path := strings.TrimRight(m[1], ".,;:)`")
		if home, ok := strings.CutPrefix(path, "~/"); ok {
			path = filepath.Join(s.roots[0], home)
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(file), path)
		}
		s.imports(path, steps-1)
	}
}

// namedText is a text that can name files, and the folders in which these can be.
type namedText struct {
	text    string
	folders []string
	isEntry bool
}

// hooks reads the programs of the folder of Claude Code, and what the hooks and these programs name.
func (s *fileSearch) hooks(folder string, commands []string) {
	var next []namedText
	add := func(path string) (text string, isNew bool) {
		if slices.Contains(notOfHooks, filepath.Base(path)) {
			return "", false
		}
		if text, isNew = s.read(path); isNew {
			next = append(next, namedText{text: text, folders: []string{filepath.Dir(path)}})
			if shell := filepath.Ext(path); shell == ".sh" || shell == ".bash" || shell == ".zsh" || shell == "" {
				next[len(next)-1].text = redirect.ReplaceAllString(text, " ")
			}
		}
		return text, isNew
	}
	for _, path := range filesIn(filepath.Join(folder, "hooks"), func(path string) bool { return hookFile.MatchString(path) || filepath.Ext(path) == "" }) {
		add(path)
	}
	for _, path := range besides(filepath.Join(folder, "skills")) {
		if hookFile.MatchString(path) && filepath.Ext(path) != ".md" {
			add(path)
		}
	}
	for _, command := range commands {
		next = append(next, namedText{redirect.ReplaceAllString(command, " "), nil, true})
		for _, started := range s.startedBy(command) {
			next = append(next, namedText{started, nil, true})
			s.names, s.found = append(s.names, ""), append(s.found, started)
		}
	}
	for range maxHookSteps {
		texts := next
		next = nil
		for _, n := range texts {
			folders := slices.Concat(n.folders, s.roots)
			if n.isEntry { // It can go into a folder first.
				folders = slices.Concat(folders, s.projects, s.foldersIn(n.text))
			}
			for _, name := range s.namesIn(n.text, n.isEntry) {
				if filepath.IsAbs(name) {
					add(name)
				}
				for _, in := range folders {
					path := filepath.Join(in, name)
					text, isNew := add(path)
					if !isNew || !n.isEntry || slices.Contains(slices.Concat(s.roots, s.projects), filepath.Dir(path)) {
						continue
					}
					added := len(next) - 1
					for _, other := range besides(filepath.Dir(path)) { // It can import them without the end of their names.
						if base := filepath.Base(other); hookFile.MatchString(other) && hasWord(text, strings.TrimSuffix(base, filepath.Ext(base))) {
							add(other)
						}
					}
					next[added].folders = append(next[added].folders, subfolders(filepath.Dir(path))...)
				}
			}
		}
	}
}

// startedBy returns the commands behind a script of package.json or a target of a Makefile, and the file of a
// module of Python.
func (s *fileSearch) startedBy(command string) (commands []string) {
	for _, root := range slices.Concat(s.roots, s.projects) {
		for _, m := range packageScript.FindAllStringSubmatch(command, -1) {
			var file struct{ Scripts map[string]string }
			if json.Unmarshal(textAt(filepath.Join(root, "package.json")), &file) == nil && file.Scripts[m[1]] != "" {
				commands = append(commands, file.Scripts[m[1]])
			}
		}
		for _, m := range makeTarget.FindAllStringSubmatch(command, -1) {
			recipe := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(m[1]) + `[ \t]*:.*(?:\n\t.*)*`)
			if text := recipe.Find(textAt(filepath.Join(root, "Makefile"))); text != nil {
				commands = append(commands, string(text))
			}
		}
	}
	for _, m := range pythonModule.FindAllStringSubmatch(command, -1) {
		file := strings.ReplaceAll(m[1], ".", "/")
		commands = append(commands, "./"+file+".py ./"+file+"/__main__.py")
	}
	return commands
}

func subfolders(folder string) (folders []string) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") && entry.Name() != "node_modules" && len(folders) < maxSubfolders {
			folders = append(folders, filepath.Join(folder, entry.Name()))
		}
	}
	return folders
}

// pathsIn returns what can be a path in a text. A path below a root begins with a slash then, also when the
// root has a space.
func (s *fileSearch) pathsIn(text string) []string {
	roots := slices.Concat(s.roots, s.projects)
	slices.SortFunc(roots, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	for _, root := range roots {
		text = strings.ReplaceAll(text, root+"/", " /")
	}
	paths := inPath.FindAllString(variable.ReplaceAllString(text, " "), -1)
	slices.Sort(paths)
	return slices.Compact(paths)
}

func (s *fileSearch) foldersIn(command string) (folders []string) {
	for _, path := range s.pathsIn(command) {
		for _, root := range slices.Concat(s.roots, s.projects) {
			if info, err := os.Stat(filepath.Join(root, path)); err == nil && info.IsDir() {
				folders = append(folders, filepath.Join(root, path))
			}
		}
	}
	return folders
}

// namesIn returns the names of the files in a text. An entry can start a program without an end.
func (s *fileSearch) namesIn(text string, isEntry bool) (names []string) {
	for _, path := range s.pathsIn(text) {
		path = strings.TrimRight(path, ".")
		isHere := strings.HasPrefix(path, "./") || strings.HasPrefix(path, "../")
		end := filepath.Ext(path)
		switch {
		case strings.Contains(path, "//") || path == "":
		case hookFile.MatchString(path):
			names = append(names, path)
			if isHere && strings.HasSuffix(end, "js") { // TypeScript names the built file.
				names = append(names, strings.TrimSuffix(path, end)+strings.ReplaceAll(end, "js", "ts"))
			}
		case isHere && !isEntry:
			for _, end := range hookEnds {
				names = append(names, path+end)
			}
		case isEntry && strings.Contains(path, "/"):
			names = append(names, path)
		}
	}
	for _, m := range pythonImport.FindAllStringSubmatch(text, -1) {
		names = append(names, strings.ReplaceAll(m[1], ".", "/")+".py")
	}
	return names
}

func besides(folder string) (paths []string) {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if !entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			paths = append(paths, filepath.Join(folder, entry.Name()))
		}
	}
	return paths
}
