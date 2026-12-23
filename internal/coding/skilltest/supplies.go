package skilltest

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"go/version"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Supplies are what the agent needs to build and test the project, and what a copy of the project alone does not have:
// its Go modules, its node_modules and its Python packages, and the go, node or python that the person has in the home
// folder. The rest of the home folder stays closed.
//
// The caches of these tools have the packages of all projects of the person, also private ones, and some have a
// password in a file. So a run gets a folder with only what this project names, and never the cache itself.
type Supplies struct {
	// Open are folders and files that the runs can read, but not change.
	Open []string
	// Programs are folders that come first on the PATH.
	Programs []string
	// Variables are for the runs.
	Variables []string
	// Packages are folders in the project that Git ignores, such as web/node_modules. Fill puts them into a copy.
	Packages []string
	// Sums are the go.work.sum files that Git ignores, as many projects have it. Go builds nothing without them.
	Sums []string
	// About says in words what the runs get, for the person.
	About []string
	// Missing says what they do not get, and why.
	Missing []string
	// Known are lines of the skill that a package has too, such as an import in an example. A run that shows one of them
	// did not see the skill.
	Known []string

	project, folder string
}

// askTime is how long a program may take to say where it is.
const askTime = 20 * time.Second

// Supply finds what a project needs. copied is a copy of the project, whose files say what that is, and folder a new
// one for the packages, which is for all runs. skill is the text of the skill, and what has it stays out: the side
// without the skill must not find it in a package. What can't be read is missing for both sides, which is fair.
func Supply(ctx context.Context, project, copied, home, folder, name, skill string) (*Supplies, error) {
	s := &Supplies{project: project, folder: folder}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return nil, fmt.Errorf("make the folder of the packages: %w", err)
	}
	names, err := git(ctx, copied, "ls-files", "-z")
	if err != nil {
		return nil, fmt.Errorf("list the files of the copy: %w", err)
	}
	has := map[string][]string{}
	for name := range strings.SplitSeq(string(names), "\x00") {
		has[filepath.Base(name)] = append(has[filepath.Base(name)], filepath.Join(copied, filepath.FromSlash(name)))
	}
	if err := s.findPackages(ctx, name, skill); err != nil {
		return nil, err
	}
	if len(has["go.mod"]) > 0 {
		if err := s.addGo(ctx, home, copied, has, name, skill); err != nil {
			return nil, err
		}
	}
	if len(has["package.json"]) > 0 {
		s.addNode(ctx, home)
	}
	if len(has["pyproject.toml"])+len(has["setup.py"])+len(has["requirements.txt"]) > 0 {
		s.addPython(ctx, home)
	}
	return s, nil
}

// miss notes several things that the runs do not get for the same reason.
func (s *Supplies) miss(names []string, why string) {
	const most = 3
	if len(names) == 0 {
		return
	}
	text := strings.Join(names[:min(most, len(names))], ", ")
	if len(names) > most {
		text += fmt.Sprintf(" and %d more", len(names)-most)
	}
	s.Missing = append(s.Missing, text+": "+why)
}

// ask runs a program of the person, only to hear where it is. It works in a folder of the project, because there are
// programs that choose their version by it.
func ask(ctx context.Context, folder, program string, args ...string) string {
	ctx, stop := context.WithTimeout(ctx, askTime)
	defer stop()
	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // G204: go, node or python of the person.
	cmd.Dir, cmd.WaitDelay = folder, time.Second
	cmd.Env = append(os.Environ(), "NODE_OPTIONS=", "GOPROXY=off") // It must not load another Go into the folders of the person.
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// sumLine is a line of go.sum: a module, its version, for a go.mod only that, and the hash.
var sumLine = regexp.MustCompile(`(?m)^(\S+) (v\S+?)(/go\.mod)? (h1:\S+)$`)

// partsOfGo are what a folder of Go has. Another one there would be of the person.
var partsOfGo = []string{"bin/go", "bin/gofmt", "pkg/tool", "pkg/include", "src", "lib", "misc", "go.env", "VERSION"}

// goLines are the lines of a go.mod that choose the version of Go.
var goLines = regexp.MustCompile(`(?m)^(go|toolchain)\s.*$`)

// findGo asks for the Go of each module of the project, and returns the newest: the runs have only one, and a newer Go
// builds the code of an older one.
func (s *Supplies) findGo(ctx context.Context, copied string, files []string) (modules, root string, err error) {
	newest, asked, without := "", map[string]bool{}, []string{}
	for _, file := range files {
		name, err := filepath.Rel(copied, file)
		if err != nil {
			return "", "", err
		}
		text, err := os.ReadFile(file) //nolint:gosec // G304: in the copy.
		if err != nil {
			return "", "", err
		}
		lines := string(bytes.Join(goLines.FindAll(text, -1), []byte("\n")))
		if asked[lines] || slices.Contains(strings.Split(filepath.ToSlash(name), "/"), "testdata") {
			continue
		}
		asked[lines] = true
		said := strings.Split(ask(ctx, filepath.Join(s.project, filepath.Dir(name)), "go", "env", "GOMODCACHE", "GOROOT", "GOVERSION"), "\n")
		if len(said) != 3 || !filepath.IsAbs(said[0]) || !filepath.IsAbs(said[1]) {
			without = append(without, filepath.ToSlash(name))
			continue
		}
		number, _, _ := strings.Cut(said[2], " ") // Its experiments come after it.
		if root == "" || version.Compare(number, newest) > 0 {
			modules, root, newest = said[0], said[1], number
		}
	}
	s.miss(without, "Go is not on the PATH, or not in the version that this file asks for")
	return modules, root, nil
}

// addGo makes a folder of modules with those that the project names in a go.sum, and opens the Go that it asks for.
func (s *Supplies) addGo(ctx context.Context, home, copied string, has map[string][]string, name, skill string) error {
	modules, root, err := s.findGo(ctx, copied, slices.Concat(has["go.work"], has["go.mod"]))
	if err != nil || root == "" {
		return err
	}
	if isIn(root, modules) { // The code of the person is there too.
		s.Missing = append(s.Missing, "Go: it is in the same folder as its modules, "+root)
		return nil
	}
	parts := make([]string, 0, len(partsOfGo))
	for _, name := range partsOfGo {
		parts = append(parts, filepath.Join(root, filepath.FromSlash(name)))
	}
	s.openRoot(home, root, parts...)
	to := filepath.Join(s.folder, "go")
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	sums := slices.Concat(has["go.sum"], has["go.work.sum"])
	for _, work := range has["go.work"] {
		name, err := filepath.Rel(copied, work+".sum")
		if err != nil {
			return err
		}
		if info, err := os.Lstat(filepath.Join(s.project, name)); err == nil && info.Mode().IsRegular() && !slices.Contains(sums, work+".sum") {
			s.Sums, sums = append(s.Sums, filepath.ToSlash(name)), append(sums, filepath.Join(s.project, name))
		}
	}
	for _, name := range sums {
		text, err := os.ReadFile(name) //nolint:gosec // G304: in the copy or the project.
		if err != nil {
			return err
		}
		for _, line := range sumLine.FindAllStringSubmatch(string(text), -1) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := supplyModule(ctx, modules, to, line[1], line[2], line[4], line[3] == ""); err != nil {
				s.Missing = append(s.Missing, fmt.Sprintf("the module %s %s: %v", line[1], line[2], err))
			}
		}
	}
	cleaned, err := clean(ctx, to, name, skill)
	if err != nil {
		return err
	}
	s.Known = append(s.Known, cleaned.known...)
	s.miss(cleaned.skill, ofSkill)
	s.Open, s.About = append(s.Open, to), append(s.About, "the modules in go.sum that Go has on this computer")
	// The version that the project asks for is running already, and in the runs Go could not check another one.
	s.Programs = append(s.Programs, filepath.Join(root, "bin"))
	s.Variables = append(s.Variables, "GOMODCACHE="+to, "GOTOOLCHAIN=local")
	return nil
}

// supplyModule gives the runs one module, or only its go.mod. Its hash must be the one of the project: a file with
// only the right name could open a private module of another project.
func supplyModule(ctx context.Context, modules, to, path, number, hash string, isWhole bool) error {
	if !filepath.IsLocal(filepath.FromSlash(path)) || strings.ContainsAny(number, `/\`) {
		return nil
	}
	path, number = filepath.FromSlash(escaped(path)), escaped(number)
	about := filepath.Join("cache", "download", path, "@v", number)
	is, end := func(text []byte) string { return strings.TrimSpace(string(text)) }, ".ziphash"
	if !isWhole {
		is, end = hashOfMod, ".mod"
	}
	text, err := os.ReadFile(filepath.Join(modules, about+end)) //nolint:gosec // G304: in the module cache.
	if errors.Is(err, fs.ErrNotExist) || err == nil && is(text) != hash {
		return nil // Most lines of a go.sum name modules that nothing needs, and Go says it when one is not there.
	}
	if err != nil {
		return err
	}
	names := []string{about + end}
	if isWhole {
		names = append(names, about+".info", path+"@"+number)
	}
	for _, name := range names {
		if err := supply(ctx, filepath.Join(modules, name), filepath.Join(to, name)); err != nil {
			return errors.Join(err, takeAway(filepath.Join(to, name)))
		}
	}
	return nil
}

// hashOfMod is the hash that a go.sum has for a go.mod.
func hashOfMod(text []byte) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%x  go.mod\n", sha256.Sum256(text)))
	return "h1:" + base64.StdEncoding.EncodeToString(sum[:])
}

// escaped is how Go writes a name for a disk that does not tell large letters from small ones.
func escaped(name string) string {
	var text strings.Builder
	for _, r := range name {
		if 'A' <= r && r <= 'Z' {
			text.WriteByte('!')
			r += 'a' - 'A'
		}
		text.WriteRune(r)
	}
	return text.String()
}

// addNode opens the node of the person when it is in the home folder, as with nvm. Of the packages that it has for all
// projects only the package managers are open, because the others can be private.
func (s *Supplies) addNode(ctx context.Context, home string) {
	program := ask(ctx, s.project, "node", "-p", "process.execPath")
	if !filepath.IsAbs(program) {
		return
	}
	bin, managers := filepath.Dir(program), []string{"npm", "corepack", "pnpm", "yarn"}
	root := filepath.Dir(bin)
	folders := []string{bin, filepath.Join(root, "include")}
	if slices.Contains(ownPrograms(home), bin) { // The other programs there are none of its business.
		folders = []string{program}
		for _, name := range append(managers, "npx", "pnpx") {
			folders = append(folders, filepath.Join(bin, name))
		}
	}
	for _, manager := range managers {
		folders = append(folders, filepath.Join(root, "lib", "node_modules", manager))
	}
	if s.openRoot(home, root, folders...) {
		s.Programs = append(s.Programs, bin)
	}
	// Where corepack has the package managers that it loaded.
	s.openIn(home, filepath.Join(cmp.Or(os.Getenv("XDG_CACHE_HOME"), filepath.Join(home, ".cache")), "node", "corepack", "v1"))
}

// addPython opens the python that the packages of the project use, or else the one on the PATH, without the packages
// that it has for all projects.
func (s *Supplies) addPython(ctx context.Context, home string) {
	programs := []string{}
	for _, folder := range s.Packages {
		if program, _ := pythonOf(filepath.Join(s.project, filepath.FromSlash(folder))); program != "" && !slices.Contains(programs, program) {
			programs = append(programs, program)
		}
	}
	if len(programs) == 0 {
		programs = append(programs, ask(ctx, s.project, "python3", "-I", "-S", "-c", "import os, sys; print(os.path.realpath(sys.executable))"))
	}
	for _, program := range programs {
		root := filepath.Dir(filepath.Dir(program))
		// The parts of Python by their names, because other programs can be in the same folder.
		folders := []string{}
		for _, name := range []string{"bin/python*", "include/python*", "lib/lib*.dylib", "lib/lib*.so*"} {
			found, _ := filepath.Glob(filepath.Join(root, filepath.FromSlash(name))) // The pattern is a good one.
			folders = append(folders, found...)
		}
		libraries, _ := filepath.Glob(filepath.Join(root, "lib", "python3*", "os.py"))
		if !filepath.IsAbs(program) || len(libraries) == 0 {
			continue
		}
		for _, library := range libraries {
			library = filepath.Dir(library)
			parts, _ := os.ReadDir(library)
			for _, part := range parts {
				if part.Name() != "site-packages" {
					folders = append(folders, filepath.Join(library, part.Name()))
				}
			}
			for _, name := range []string{"pip", "setuptools"} {
				folders = append(folders, filepath.Join(library, "site-packages", name))
			}
		}
		if s.openRoot(home, root, folders...) {
			s.Programs = append(s.Programs, filepath.Join(root, "bin"))
		}
	}
}

// aboutPython are the lines of a pyvenv.cfg that name the Python that made it.
var aboutPython = regexp.MustCompile(`(?m)^(executable|home)[ \t]*=[ \t]*(\S.*?)\s*$`)

// pythonOf is the real program behind a folder with Python packages, or nothing for another folder. isCopied is for one
// that has a copy of the program and no link to it.
func pythonOf(packages string) (program string, isCopied bool) {
	about, err := os.ReadFile(filepath.Join(packages, "pyvenv.cfg")) //nolint:gosec // G304: a folder of the project.
	if err != nil {
		return "", false
	}
	packages, err = filepath.EvalSymlinks(packages)
	if err != nil {
		return "", false
	}
	program, err = filepath.EvalSymlinks(filepath.Join(packages, "bin", "python"))
	if err != nil {
		return "", false
	}
	if !isIn(packages, program) {
		return program, false
	}
	for _, line := range aboutPython.FindAllStringSubmatch(string(about), -1) {
		places := []string{line[2]}
		if line[1] == "home" {
			places = []string{filepath.Join(line[2], "python3"), filepath.Join(line[2], "python")}
		}
		for _, place := range places {
			if program, err := filepath.EvalSymlinks(place); err == nil && filepath.IsAbs(program) && !isIn(packages, program) {
				return program, true
			}
		}
	}
	return "", true
}

// checkPython says why a copy of Python packages can't work. Fill writes into its bin and its pyvenv.cfg, so none of
// them may be a link: what it writes would be in the folder of the person.
func checkPython(from, to string) error {
	about, err := os.Lstat(filepath.Join(to, "pyvenv.cfg"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil // Of another language.
	}
	if err != nil {
		return err
	}
	bin, err := os.Lstat(filepath.Join(to, "bin"))
	if err != nil {
		return err
	}
	if !about.Mode().IsRegular() || !bin.IsDir() {
		return errors.New("its bin or its pyvenv.cfg is a link")
	}
	if program, _ := pythonOf(from); program == "" {
		return errors.New("the Python that made it is gone")
	}
	return nil
}

// openRoot opens these folders of a program, when it is in the home folder. Any other place is open already.
func (s *Supplies) openRoot(home, root string, folders ...string) bool {
	if !s.openIn(home, folders...) {
		return false
	}
	s.About = append(s.About, root)
	return true
}

// ownPrograms are the folders where the person puts programs of their own.
func ownPrograms(home string) []string {
	return []string{filepath.Join(home, "bin"), filepath.Join(home, ".local", "bin")}
}

// openIn opens those of the folders that are really in a folder of their own in the home folder, and that have no file
// with a password.
func (s *Supplies) openIn(home string, folders ...string) (isAny bool) {
	for _, folder := range folders {
		place, err := filepath.EvalSymlinks(folder)
		if err != nil {
			continue
		}
		if !isIn(home, place) || place == home || slices.Contains(ownPrograms(home), place) || !canBeRule(place) {
			continue
		}
		open := withoutSecrets(place)
		if folder != place && len(open) == 1 && open[0] == place && canBeRule(folder) {
			open = append(open, folder) // The PATH can have the name of a link.
		}
		s.Open = append(s.Open, open...)
		isAny = isAny || len(open) > 0
	}
	return isAny
}

// signInFile is for the files with a password or a key in the folders of these tools.
var signInFile = regexp.MustCompile(`^(\.env(\..*)?|\.?npmrc|\.yarnrc(\.yml)?|pip\.(conf|ini)|\.netrc|_netrc|\.pypirc|\.git-credentials|credentials(\.(json|toml|ya?ml|ini))?|auth\.json|` +
	`\.pgpass|\.?htpasswd|\.mcp\.json|settings\.local\.json|id_(rsa|dsa|ecdsa|ed25519)|.*\.(p12|pfx|jks|keystore|kdbx|tfvars|tfstate))$`)

// withoutSecrets are the parts of a folder that have no such file, or the folder itself. An open folder wins over a
// closed file in it, so there is no other way to leave one out.
func withoutSecrets(folder string) []string {
	entries, err := os.ReadDir(folder)
	if err != nil {
		if info, err := os.Stat(folder); err == nil && info.Mode().IsRegular() && !signInFile.MatchString(filepath.Base(folder)) {
			return []string{folder}
		}
		return nil
	}
	parts, isWhole := []string{}, true
	for _, entry := range entries {
		place := filepath.Join(folder, entry.Name())
		if !entry.IsDir() {
			if signInFile.MatchString(entry.Name()) {
				isWhole = false
			} else if canBeRule(place) {
				parts = append(parts, place)
			}
			continue
		}
		open := withoutSecrets(place)
		if len(open) != 1 || open[0] != place {
			isWhole = false
		}
		parts = append(parts, open...)
	}
	if isWhole {
		return []string{folder}
	}
	return parts
}

// packageFolders are the names of folders with the packages of a project.
var packageFolders = []string{"node_modules", ".venv", "venv"}

// mostCopied is how much the packages can have on a disk that can't clone them, because each run gets a copy.
var mostCopied int64 = 1 << 30

// findPackages copies the packages of the project once.
func (s *Supplies) findPackages(ctx context.Context, name, skill string) error {
	ignored, err := git(ctx, s.project, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return fmt.Errorf("find the packages of the project: %w", err)
	}
	if err := os.MkdirAll(s.at(""), 0o700); err != nil {
		return err
	}
	size, isFree := int64(0), canClone(s.at(""))
	for entry := range strings.SplitSeq(string(ignored), "\x00") {
		folder, isFolder := strings.CutSuffix(entry, "/")
		if !slices.Contains(packageFolders, filepath.Base(folder)) || !filepath.IsLocal(filepath.FromSlash(folder)) ||
			strings.HasPrefix(folder, ".") && strings.Contains(folder, "/") { // Of an agent, such as .claude/skills/x/node_modules.
			continue
		}
		from, to := filepath.Join(s.project, filepath.FromSlash(folder)), s.at(folder)
		if err := ctx.Err(); err != nil {
			return err
		}
		if !isFolder {
			s.miss([]string{folder}, "it is a link")
			continue
		}
		more, err := int64(0), error(nil)
		if !isFree {
			more, err = sizeOf(ctx, from)
		}
		if err == nil && size+more > mostCopied {
			err = errors.New("it is too large to copy it for each run")
		}
		if err == nil {
			err = supply(ctx, from, to)
		}
		cleaned := &contents{}
		if err == nil {
			cleaned, err = clean(ctx, to, name, skill)
		}
		if err == nil {
			err = checkPython(from, to)
		}
		if err != nil {
			if err := errors.Join(ctx.Err(), takeAway(to)); err != nil {
				return err
			}
			s.Missing = append(s.Missing, fmt.Sprintf("%s: %v", folder, err))
			continue
		}
		size += more
		s.Known = append(s.Known, cleaned.known...)
		s.miss(in(folder, cleaned.skill), ofSkill)
		s.miss(in(folder, s.leadOut(folder, cleaned.links)), "a link that leads out of the project")
		s.Packages, s.About = append(s.Packages, folder), append(s.About, folder)
	}
	return nil
}

var (
	// aboutPackages are the files where package managers write the address that a package came from.
	aboutPackages = []string{"package.json", ".package-lock.json", ".yarn-integrity", ".yarn-state.yml", ".modules.yaml", "lock.yaml", "direct_url.json"}
	inAddress     = regexp.MustCompile(`://[^/\s"'@]+@`)
	// token is secretText without the start of a private key, which many programs name.
	token      = regexp.MustCompile(strings.TrimPrefix(secretText.String(), "-----BEGIN [A-Z ]*PRIVATE KEY-----|"))
	privateKey = []byte("PRIVATE KEY-----")
	// wholeKey is for a real key. The descriptions of many programs have only its first line.
	wholeKey = regexp.MustCompile(`(?s)PRIVATE KEY-{5}.{0,200}?[A-Za-z0-9+/]{40}`)
	// code can have a key for its tests, and nothing works without it.
	code = regexp.MustCompile(`\.([cm]?[jt]sx?|pyi?|go|map|rs|c|h|cc|cpp|rb|php|java|sh)$`)
	// words are texts for a reader.
	words = regexp.MustCompile(`(?i)\.(md|mdx|mdc|markdown|rst|txt)$`)
	// fence is the first or the last line of a block of code in Markdown, also in a list.
	fence = regexp.MustCompile("^[ \\t>]*(?:(?:[-*+]|\\d+[.)])[ \\t]+)*(```+|~~~+)([^`]*)$")

	skillFile = regexp.MustCompile(`^SKILL\.md$`)
	// partsOfSkills are the folders that many skills have beside SKILL.md.
	partsOfSkills = []string{"references", "reference", "scripts"}
	// startOfPackage is in the first folder of a package, and startOfCode in each folder of code that others use. A
	// skill can have a script, which is no such code.
	startOfPackage = regexp.MustCompile(`^(package\.json|go\.mod)$`)
	startOfCode    = regexp.MustCompile(`^(__init__\.pyi?|.*\.go|index\.[cm]?[jt]sx?)$`)
)

// tokenStarts are how the texts of token begin. To look for them first is many times faster.
var tokenStarts = [][]byte{
	[]byte("AKIA"), []byte("ghp_"), []byte("gho_"), []byte("ghu_"), []byte("ghs_"), []byte("ghr_"), []byte("github_pat_"), []byte("sk-ant-"),
	[]byte("xoxa-"), []byte("xoxb-"), []byte("xoxp-"), []byte("xoxr-"), []byte("glpat-"),
}

func withoutTokens(text []byte) []byte {
	if !slices.ContainsFunc(tokenStarts, func(start []byte) bool { return bytes.Contains(text, start) }) {
		return text
	}
	return token.ReplaceAll(text, []byte("x"))
}

// hasKey says if a file is there for a private key.
func hasKey(name string, text []byte) bool {
	if !bytes.Contains(text, privateKey) {
		return false
	}
	end := filepath.Ext(name)
	return end == ".pem" || end == ".key" || !code.MatchString(name) && wholeKey.Match(text)
}

// ofSkill is why a part of a package is missing.
const ofSkill = "it has text of the skill, which the side without the skill must not see"

// contents are what clean saw.
type contents struct {
	// skill has what it took away because of the skill, and links has the links. All names are relative.
	skill, links []string
	// known has the lines of the skill in the files that stay.
	known []string
}

// clean takes what can be private out of the copy of the packages: files with a password, keys in a text, histories of
// Git, and the skill. The files are the ones of the person under a second name, so it writes none, but puts another
// one in its place.
//
// A text for a reader is emptied when it has several lines of the skill. Code only when it has several of its sentences,
// because the examples in a skill have lines that are everywhere, such as imports, and without that code nothing builds.
func clean(ctx context.Context, folder, name, skill string) (*contents, error) {
	c, found, known := &contents{}, map[string]bool{}, map[string]bool{}
	lines, sentences := LinesOf(skill), LinesOf(outsideExamples(skill))
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err := errors.Join(err, ctx.Err()); err != nil {
			return err
		}
		place, err := filepath.Rel(folder, path)
		if err != nil {
			return err
		}
		isSkill := isOfSkill(filepath.ToSlash(place), name)
		if entry.Name() == ".git" || place == ".cache" || signInFile.MatchString(entry.Name()) && !entry.IsDir() || isSkill {
			if isSkill {
				c.skill = append(c.skill, filepath.ToSlash(place))
			}
			if err := takeOut(path); err != nil {
				return err
			}
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			c.links = append(c.links, place)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		isAbout := slices.Contains(aboutPackages, entry.Name())
		if info.Size() > 4<<20 && !isAbout { // Not a text that a person wrote.
			return nil
		}
		text, err := os.ReadFile(path) //nolint:gosec // G304: in the copy.
		if err != nil {
			return err
		}
		if bytes.IndexByte(text[:min(8000, len(text))], 0) >= 0 { // A program or a picture.
			return nil
		}
		if hasKey(entry.Name(), text) {
			return takeOut(path)
		}
		if hasLines(text, sentences) || words.MatchString(path) && hasLines(text, lines) {
			parts, err := partsOfSkill(folder, path)
			if err != nil {
				return err
			}
			for _, part := range parts {
				found[part] = true
			}
			return nil
		}
		for _, line := range lines {
			if !known[line] && bytes.Contains(text, []byte(line)) {
				known[line] = true
			}
		}
		cleaned := withoutTokens(text)
		if isAbout {
			cleaned = inAddress.ReplaceAll(cleaned, []byte("://"))
		}
		if bytes.Equal(cleaned, text) {
			return nil
		}
		if err := takeOut(path); err != nil {
			return err
		}
		return os.WriteFile(path, cleaned, info.Mode().Perm())
	})
	if err != nil {
		return nil, err
	}
	for _, path := range slices.Sorted(maps.Keys(found)) {
		info, err := os.Lstat(path)
		if err != nil { // It was in a folder that is out already.
			continue
		}
		name, err := filepath.Rel(folder, path)
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			err = takeOut(path)
		} else {
			err = empty(path, info)
		}
		if err != nil {
			return nil, err
		}
		c.skill = append(c.skill, filepath.ToSlash(name))
	}
	c.known = slices.Sorted(maps.Keys(known))
	return c, nil
}

// outsideExamples is a text in Markdown without its blocks of code.
func outsideExamples(text string) string {
	var out strings.Builder
	mark := ""
	for line := range strings.Lines(text) {
		start := fence.FindStringSubmatch(strings.TrimRight(line, "\r\n"))
		switch isFence := len(start) == 3; {
		case mark == "" && !isFence:
			out.WriteString(line)
		case mark == "":
			mark = start[1]
		case isFence && strings.TrimSpace(start[2]) == "" && strings.HasPrefix(start[1], mark):
			mark = ""
		}
	}
	return out.String()
}

// partsOfSkill are what has to go with a file that has the text of the skill. In the folder of a skill that is all of
// it, because its other files say the same in other words. A package that is a skill itself keeps its code, but no
// text for a reader.
func partsOfSkill(folder, path string) ([]string, error) {
	for place := filepath.Dir(path); place != folder && isIn(folder, place); place = filepath.Dir(place) {
		if slices.Contains(packageFolders, filepath.Base(place)) || filepath.Base(place) == "site-packages" {
			break
		}
		entries, err := os.ReadDir(place)
		if err != nil {
			return nil, err
		}
		has := func(name *regexp.Regexp) bool {
			return slices.ContainsFunc(entries, func(entry fs.DirEntry) bool { return name.MatchString(entry.Name()) })
		}
		isPackage := has(startOfPackage) || strings.Contains(filepath.Base(place), "@v") // Of Go.
		if !has(skillFile) {
			if isPackage {
				break
			}
			continue
		}
		if !isPackage && !has(startOfCode) {
			return []string{place}, nil
		}
		parts := []string{path}
		err = filepath.WalkDir(place, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && entry.IsDir() && slices.Contains(packageFolders, entry.Name()) {
				return fs.SkipDir
			}
			if err == nil && entry.Type().IsRegular() && (words.MatchString(path) || slices.Contains(partsOfSkills, filepath.Base(filepath.Dir(path)))) {
				parts = append(parts, path)
			}
			return err
		})
		return parts, err
	}
	return []string{path}, nil
}

// empty takes the text out of a file and leaves the file, because a program can ask for it, and Go builds nothing
// without a file that the code names. The head of the file about a Python package has its version.
func empty(path string, info fs.FileInfo) error {
	var head []byte
	if name := filepath.Base(path); name == "METADATA" || name == "PKG-INFO" {
		text, err := os.ReadFile(path) //nolint:gosec // G304: in the copy.
		if err != nil {
			return err
		}
		head, _, _ = bytes.Cut(bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n")), []byte("\n\n"))
		head = append(head, '\n')
	}
	if err := takeOut(path); err != nil {
		return err
	}
	return os.WriteFile(path, head, info.Mode().Perm()) //nolint:gosec // G306: as it was.
}

// sizeOf is how much room the files of a folder take.
func sizeOf(ctx context.Context, folder string) (size int64, err error) {
	err = filepath.WalkDir(folder, func(_ string, entry fs.DirEntry, err error) error {
		if err := errors.Join(err, ctx.Err()); err != nil || !entry.Type().IsRegular() {
			return err
		}
		info, err := entry.Info()
		if err == nil {
			size += info.Size()
		}
		return err
	})
	return size, err
}

// takeOut deletes a part of a copy. Go closes the folders of its modules, and a clone keeps that.
func takeOut(path string) error {
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil { //nolint:gosec // G302: a folder needs the x.
		return err
	}
	return takeAway(path)
}

// in puts a folder before each name.
func in(folder string, names []string) []string {
	all := make([]string, 0, len(names))
	for _, name := range names {
		all = append(all, folder+"/"+filepath.ToSlash(name))
	}
	return all
}

// leadOut are those of the links in a folder of packages that lead to something outside the project, which stays closed.
// A link with the whole path is one of them, because it leads to the project of the person and not to the copy.
func (s *Supplies) leadOut(folder string, links []string) (names []string) {
	for _, name := range links {
		link, err := os.Readlink(filepath.Join(s.at(folder), name))
		if err != nil || filepath.Dir(name) == "bin" && strings.HasPrefix(filepath.Base(name), "python") { // movePython makes them anew.
			continue
		}
		from := filepath.Join(s.project, filepath.FromSlash(folder), name)
		if _, err := os.Stat(from); err != nil { // It leads to nothing for the person too.
			continue
		}
		if filepath.IsAbs(link) || !isIn(s.project, filepath.Join(filepath.Dir(from), link)) {
			names = append(names, name)
		}
	}
	return names
}

// hasLines says if a text has several lines of the skill.
func hasLines(text []byte, lines []string) bool {
	found := 0
	for _, line := range lines {
		if bytes.Contains(text, []byte(line)) {
			found++
		}
	}
	return found > 0 && found >= min(2, len(lines))
}

// canClone says if the disk copies the files of a folder without taking room for them.
func canClone(folder string) bool {
	to := folder + ".clone"
	defer func() { _ = takeAway(to) }()
	return cloneTree(folder, to) == nil
}

func (s *Supplies) at(folder string) string {
	return filepath.Join(s.folder, "packages", filepath.FromSlash(folder))
}

// Fill puts the packages of the project into a copy of it. Git ignores them there, as in the project.
func (s *Supplies) Fill(ctx context.Context, folder string) error {
	if len(s.Packages)+len(s.Sums) == 0 {
		return nil
	}
	rules := ""
	for _, name := range s.Sums {
		text, err := os.ReadFile(filepath.Join(s.project, filepath.FromSlash(name))) //nolint:gosec // G304: of the project.
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(folder, filepath.FromSlash(name)), text, 0o600); err != nil {
			return err
		}
		rules += "/" + name + "\n"
	}
	for _, name := range s.Packages {
		to := filepath.Join(folder, filepath.FromSlash(name))
		if _, err := os.Lstat(filepath.Dir(to)); err != nil { // Its folder has nothing that Git knows.
			continue
		}
		if err := putTree(ctx, s.at(name), to, copyRegular); err != nil {
			return fmt.Errorf("copy %s: %w", name, err)
		}
		if err := movePython(name, s.project, folder); err != nil {
			return fmt.Errorf("copy %s: %w", name, err)
		}
		rules += "/" + name + "\n"
	}
	info := filepath.Join(folder, ".git", "info")
	if err := os.MkdirAll(info, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(info, "exclude"), []byte(rules), 0o600)
}

var pythonHome = regexp.MustCompile(`(?m)^home\s*=.*$`)

// movePython writes the new place of the project into the files of Python packages that name the old one: the programs,
// and the links to the project's own code.
func movePython(name, from, to string) error {
	program, _ := pythonOf(filepath.Join(from, filepath.FromSlash(name)))
	if program == "" {
		return nil
	}
	packages := filepath.Join(to, filepath.FromSlash(name))
	bin, about := filepath.Join(packages, "bin"), filepath.Join(packages, "pyvenv.cfg")
	text, err := os.ReadFile(about) //nolint:gosec // G304: in the copy.
	if err != nil {
		return err
	}
	text = pythonHome.ReplaceAllLiteral(text, []byte("home = "+filepath.Dir(program)))
	if err := os.WriteFile(about, text, 0o600); err != nil {
		return err
	}
	entries, err := os.ReadDir(bin)
	if err != nil {
		return err
	}
	for _, entry := range entries { // python, python3 and python3.13, and which of them leads out differs.
		place := filepath.Join(bin, entry.Name())
		link, err := os.Readlink(place)
		if err != nil || !strings.HasPrefix(entry.Name(), "python") || !filepath.IsAbs(link) && isIn(packages, filepath.Join(bin, link)) {
			continue
		}
		// It can go over another link in a closed folder, such as ~/.local/bin.
		if err := errors.Join(os.Remove(place), os.Symlink(program, place)); err != nil {
			return err
		}
	}
	return filepath.WalkDir(packages, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		isProgram := filepath.Dir(path) == bin
		if !isProgram && filepath.Ext(path) != ".pth" && !strings.HasPrefix(entry.Name(), "__editable__") {
			return nil
		}
		info, err := entry.Info()
		if err != nil || info.Size() > 1<<20 {
			return err
		}
		text, err := os.ReadFile(path) //nolint:gosec // G304: in the copy.
		if err != nil || !bytes.Contains(text, []byte(from)) {
			return err
		}
		return os.WriteFile(path, bytes.ReplaceAll(text, []byte(from), []byte(to)), info.Mode().Perm()) //nolint:gosec // G306: as it was.
	})
}

// supply puts a file or a folder at another place, without an error when it is not there. Nothing may write to that
// place later: where the disk can't clone, the files there are the same ones as before, under a second name.
func supply(ctx context.Context, from, to string) error {
	info, err := os.Lstat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := os.Lstat(to); err == nil {
		return nil // Two files named it.
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		return linkRegular(from, to, info)
	}
	return putTree(ctx, from, to, linkRegular)
}

func linkRegular(from, to string, info fs.FileInfo) error {
	if os.Link(from, to) == nil {
		return nil
	}
	return copyRegular(from, to, info) // It is on another disk.
}

// putTree copies a folder with its links as they are. With copyRegular nothing that is written to one of the two shows
// in the other.
func putTree(ctx context.Context, from, to string, put func(from, to string, info fs.FileInfo) error) error {
	if cloneTree(from, to) == nil {
		return nil
	}
	if err := takeAway(to); err != nil { // What a clone left that stopped in the middle.
		return err
	}
	return filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
		if err := errors.Join(err, ctx.Err()); err != nil {
			return err
		}
		name, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, name)
		switch {
		case entry.IsDir():
			return os.Mkdir(target, 0o700)
		case entry.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case entry.Type().IsRegular():
			info, err := entry.Info()
			if err != nil {
				return err
			}
			return put(path, target, info)
		}
		return nil
	})
}

func copyRegular(from, to string, info fs.FileInfo) error {
	source, err := os.Open(from) //nolint:gosec // G304: a package of the person.
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	target, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()|0o200) //nolint:gosec // G304: in a new folder.
	if err != nil {
		return err
	}
	_, err = io.Copy(target, source)
	return errors.Join(err, target.Close(), os.Chtimes(to, info.ModTime(), info.ModTime()))
}

// takeAway deletes a folder of copies, also one that a program closed, as Go does with its modules.
func takeAway(folder string) error {
	_ = filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if entry != nil && entry.IsDir() && err == nil { // It comes here before its files are read.
			_ = os.Chmod(path, 0o700) //nolint:gosec // G302: a folder needs the x.
		}
		return nil
	})
	return os.RemoveAll(folder)
}
