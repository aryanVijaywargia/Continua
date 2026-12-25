package skilltest

import (
	"archive/zip"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"go/version"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	slashed "path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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
	// Sums are the go.work.sum files that Git ignores, as many projects have it, and those that lack lines, by their names
	// in the project. Go builds nothing without them.
	Sums map[string][]byte
	// About says in words what the runs get, for the person.
	About []string
	// Missing says what they do not get, and why.
	Missing []string
	// Known are lines of the skill that a package has too, such as an import in an example. A run that shows one of them
	// did not see the skill.
	Known []string

	// Private are packages that did not come from a public server, as far as their files say it.
	Private []string

	project, folder string
	// pythons has the place in the supplies for each program of Python that has one.
	pythons map[string]string
}

// askTime is how long a program may take to say where it is.
const askTime = 20 * time.Second

// Supply finds what a project needs. copied is a copy of the project, whose files say what that is, and folder a new
// one for the packages, which is for all runs. skill is the text of the skill, and what has it stays out: the side
// without the skill must not find it in a package. What can't be read is missing for both sides, which is fair.
func Supply(ctx context.Context, project, copied, home, folder, name, skill string) (*Supplies, error) {
	s := &Supplies{project: project, folder: folder, pythons: map[string]string{}, Sums: map[string][]byte{}}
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
		s.addNode(ctx, home, has)
	}
	if len(has["pnpm-lock.yaml"]) > 0 { // For the version in the package.json it would go to the network, also when its own is as good.
		s.Variables = append(s.Variables, "npm_config_manage_package_manager_versions=false")
	}
	if len(has["pyproject.toml"])+len(has["setup.py"])+len(has["requirements.txt"]) > 0 {
		if err := s.addPython(ctx, home, name, skill); err != nil {
			return nil, err
		}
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

// goLine has the oldest Go that can build a module.
var goLine = regexp.MustCompile(`(?m)^go\s+([\w.]+)`)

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
		wanted := ""
		if line := goLine.FindStringSubmatch(lines); line != nil {
			wanted = "go" + line[1]
		}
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
		if version.Compare(number, wanted) < 0 {  // Go could not load the one that the file asks for.
			without = append(without, filepath.ToSlash(name))
			continue
		}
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
	private := ask(ctx, s.project, "go", "env", "GOPRIVATE", "GONOPROXY", "GONOSUMDB")
	if err := s.findSums(ctx, copied, modules, root, has); err != nil {
		return err
	}
	sums := slices.Collect(maps.Values(s.Sums))
	for _, name := range slices.Concat(has["go.sum"], has["go.work.sum"]) {
		text, err := os.ReadFile(name) //nolint:gosec // G304: in the copy.
		if err != nil {
			return err
		}
		sums = append(sums, text)
	}
	for _, text := range sums {
		for _, line := range sumLine.FindAllStringSubmatch(string(text), -1) {
			if err := ctx.Err(); err != nil {
				return err
			}
			if line[3] == "" && isPrivateModule(private, line[1]) {
				if _, err := os.Lstat(filepath.Join(modules, filepath.FromSlash(escaped(line[1])+"@"+escaped(line[2])))); err == nil {
					s.notePrivate(line[1])
				}
			}
			if err := supplyModule(ctx, modules, to, line[1], line[2], line[4], line[3] == ""); err != nil {
				s.Missing = append(s.Missing, fmt.Sprintf("the module %s %s: %v", line[1], line[2], err))
			}
		}
	}
	s.Variables = append(s.Variables, "GOMODCACHE="+to, "GOTOOLCHAIN=local")
	// The version that the project asks for is running already, and in the runs Go could not check another one.
	s.Programs = append(s.Programs, filepath.Join(root, "bin"))
	cleaned, err := clean(ctx, to, name, skill)
	if err != nil {
		s.Missing = append(s.Missing, fmt.Sprintf("the modules of Go: %v", err))
		return errors.Join(ctx.Err(), takeAway(to))
	}
	all := len(cleaned.secret)
	cleaned.secret = slices.DeleteFunc(cleaned.secret, func(file string) bool {
		return !slices.ContainsFunc(s.Private, func(module string) bool { return strings.HasPrefix(file, escaped(module)+"@") })
	})
	if n := all - len(cleaned.secret); n > 0 { // Their tests have many, and nobody misses them.
		s.Missing = append(s.Missing, fmt.Sprintf("%d files in other modules of Go, because of %s", n, canHaveKey))
	}
	s.note("the modules of Go", cleaned)
	s.Open, s.About = append(s.Open, to), append(s.About, "the modules in go.sum that Go has on this computer")
	return nil
}

// findSums takes each go.work.sum that Git ignores from the project, and lets Go add the lines that the copy needs: it can
// be of another commit, whose go.sum files have other modules. One that Git has can lack lines too, because Go adds them
// at each build and nobody has to commit that. For one line that is missing Go would go to the network.
func (s *Supplies) findSums(ctx context.Context, copied, modules, root string, has map[string][]string) error {
	for _, work := range has["go.work"] {
		name, err := filepath.Rel(copied, work+".sum")
		if err != nil {
			return err
		}
		from, isOfGit := s.project, slices.Contains(has["go.work.sum"], work+".sum")
		if isOfGit {
			from = copied
		}
		var text []byte
		info, err := os.Lstat(filepath.Join(from, name))
		// Tests of the project read what is in testdata, and through a link another file would change.
		if isOfGit && (err != nil || !info.Mode().IsRegular() || slices.Contains(strings.Split(filepath.ToSlash(name), "/"), "testdata")) {
			continue
		}
		if err == nil && info.Mode().IsRegular() {
			if text, err = os.ReadFile(filepath.Join(from, name)); err != nil { //nolint:gosec // G304: of the project.
				return err
			}
		}
		whole, err := s.completeSum(ctx, copied, name, modules, root, text)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			s.Missing = append(s.Missing, fmt.Sprintf("lines of %s that this state of the project can need: %v", filepath.ToSlash(name), err))
			whole = text
		}
		if len(whole) > 0 && (!isOfGit || !bytes.Equal(whole, text)) {
			s.Sums[filepath.ToSlash(name)] = whole
		}
	}
	return nil
}

// completeSum adds the lines in a copy of its own, outside of the lock but with nothing that could run or load something:
// `go list` reads the imports and compiles nothing, it finds no other program, its settings are only these, and its only
// server is the folder of the modules that are on this computer. As each build of the person does, it can unpack one of them.
func (s *Supplies) completeSum(ctx context.Context, copied, name, modules, root string, text []byte) (_ []byte, err error) {
	const longest = time.Minute
	ctx, stop := context.WithTimeout(ctx, longest)
	defer stop()
	place := filepath.Join(s.folder, "sums")
	defer func() { err = errors.Join(err, takeAway(place)) }()
	if _, err := Copy(ctx, copied, filepath.Join(place, "copy"), ""); err != nil {
		return nil, err
	}
	sum, nothing := filepath.Join(place, "copy", name), filepath.Join(place, "nothing")
	if err := errors.Join(os.Mkdir(nothing, 0o700), os.WriteFile(sum, text, 0o600), quietGo(place)); err != nil {
		return nil, err
	}
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, filepath.Join(root, "bin", "go"), args...) //nolint:gosec // G204: the Go of the project.
		cmd.Dir, cmd.WaitDelay = filepath.Dir(sum), time.Second
		cmd.Env = goVariables(place, nothing, modules, packedModules(modules))
		out, err := cmd.Output()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			said, _, _ := strings.Cut(strings.TrimSpace(string(exit.Stderr)), "\n")
			return nil, fmt.Errorf("%w: %s", err, said)
		}
		return out, err
	}
	out, err := run("work", "edit", "-json")
	if err != nil {
		return nil, err
	}
	var work struct{ Use []struct{ DiskPath string } }
	if err := json.Unmarshal(out, &work); err != nil {
		return nil, err
	}
	list := []string{"list", "-e", "-deps", "-test", "--"}
	for _, use := range work.Use {
		if filepath.IsLocal(use.DiskPath) {
			list = append(list, "./"+slashed.Join(filepath.ToSlash(use.DiskPath), "..."))
		}
	}
	if _, err := run(list...); err != nil {
		return nil, err
	}
	return os.ReadFile(sum) //nolint:gosec // G304: in the copy.
}

// isPrivateModule says if one of the patterns of the person, as in GOPRIVATE, has the module or a folder above it.
func isPrivateModule(patterns, module string) bool {
	parts := strings.Split(module, "/")
	return slices.ContainsFunc(strings.FieldsFunc(patterns, func(r rune) bool { return r == ',' || r == '\n' }), func(pattern string) bool {
		pattern = strings.TrimSuffix(pattern, "/")
		n := strings.Count(pattern, "/") + 1
		if pattern == "" || n > len(parts) {
			return false
		}
		is, err := slashed.Match(pattern, strings.Join(parts[:n], "/"))
		return err == nil && is
	})
}

func (s *Supplies) notePrivate(name string) {
	if !slices.Contains(s.Private, name) {
		s.Private = append(s.Private, name)
	}
}

// publicPackages are the servers of packages for all.
var publicPackages = regexp.MustCompile(`^https?://(registry\.npmjs\.org|npm\.jsr\.io|registry\.yarnpkg\.com|files\.pythonhosted\.org|pypi\.org)/`)

// findPrivate looks in the files of the package managers for packages from another server. npm names it for each package,
// pnpm for a group, and Python only for one that has an address of its own. What they do not say, nobody knows here.
func (s *Supplies) findPrivate(folder string) {
	isOther := func(address string) bool {
		return strings.Contains(address, "://") && !strings.HasPrefix(address, "file:") && !publicPackages.MatchString(address)
	}
	var npm struct {
		Packages map[string]struct{ Resolved string }
	}
	if text, err := os.ReadFile(filepath.Join(folder, ".package-lock.json")); err == nil && json.Unmarshal(text, &npm) == nil { //nolint:gosec // G304: in the copy.
		for _, name := range slices.Sorted(maps.Keys(npm.Packages)) {
			if isOther(npm.Packages[name].Resolved) {
				parts := strings.Split(name, "node_modules/")
				s.notePrivate(parts[len(parts)-1])
			}
		}
	}
	if text, err := os.ReadFile(filepath.Join(folder, ".modules.yaml")); err == nil { //nolint:gosec // G304: in the copy.
		for _, line := range registryOfPnpm.FindAllSubmatch(text, -1) {
			if isOther(string(line[2])) {
				s.notePrivate(map[bool]string{true: "all from " + string(line[2]), false: string(line[1]) + "/*"}[string(line[1]) == "default"])
			}
		}
	}
	abouts, _ := filepath.Glob(filepath.Join(folder, "lib", "python3*", "site-packages", "*.dist-info", "direct_url.json")) // The pattern is a good one.
	for _, about := range abouts {
		var is struct{ URL string }
		if text, err := os.ReadFile(about); err == nil && json.Unmarshal(text, &is) == nil && isOther(is.URL) { //nolint:gosec // G304: in the copy.
			name, _, _ := strings.Cut(filepath.Base(filepath.Dir(about)), "-")
			s.notePrivate(name)
		}
	}
}

// registryOfPnpm is a line below "registries" in its .modules.yaml, which is YAML or JSON.
var registryOfPnpm = regexp.MustCompile(`(?m)^\s+["']?(default|@[\w.-]+)["']?:\s+["']?(https?://[^\s"',]+)`)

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

// managers are the programs that load packages for Node.
var managers = []string{"npm", "corepack", "pnpm", "yarn"}

// lockOf are the files of the projects that use them.
var lockOf = map[string]string{"npm": "package-lock.json", "pnpm": "pnpm-lock.yaml", "yarn": "yarn.lock"}

// addNode opens the node of the person when it is in the home folder, as with nvm. Of the programs and the packages that
// it has for all projects only the package managers are open, because the others can be private.
func (s *Supplies) addNode(ctx context.Context, home string, has map[string][]string) {
	program := ask(ctx, s.project, "node", "-p", "process.execPath")
	if !filepath.IsAbs(program) {
		return
	}
	bin := filepath.Dir(program)
	root := filepath.Dir(bin)
	folders := []string{program}
	for _, name := range append(slices.Clone(managers), "npx", "pnpx", "yarnpkg") {
		folders = append(folders, filepath.Join(bin, name))
	}
	if !slices.Contains(ownPrograms(home), bin) {
		folders = append(folders, filepath.Join(root, "include"))
	}
	for _, manager := range managers {
		folders = append(folders, filepath.Join(root, "lib", "node_modules", manager))
	}
	if s.openRoot(home, root, folders...) {
		s.Programs = append(s.Programs, bin)
	}
	for _, manager := range managers { // It can be of another Node, or have a place of its own.
		place := filepath.Join(bin, manager)
		if _, err := os.Stat(place); err != nil {
			if place, err = exec.LookPath(manager); err != nil || !filepath.IsAbs(place) {
				continue
			}
		}
		program, err := filepath.EvalSymlinks(place)
		if err != nil || !isIn(home, program) {
			continue
		}
		if startsAnother(program) {
			_, err := os.Stat(filepath.Join(root, "lib", "node_modules", manager)) // Then this is what it starts.
			if err != nil && len(has[lockOf[manager]]) > 0 {
				s.Missing = append(s.Missing, manager+": "+place+" only starts a program at another place")
			}
			continue
		}
		s.openRoot(home, place, place, packageOf(program))
	}
	// Where corepack has the package managers that it loaded.
	s.openIn(home, filepath.Join(cmp.Or(os.Getenv("XDG_CACHE_HOME"), filepath.Join(home, ".cache")), "node", "corepack", "v1"))
}

// startsAnother is for the small programs that asdf, Volta and pnpm have in the place of a package manager.
func startsAnother(program string) bool {
	if filepath.Base(program) == "volta-shim" {
		return true
	}
	file, err := os.Open(program) //nolint:gosec // G304: a program of the person.
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	start := make([]byte, 100)
	n, _ := io.ReadFull(file, start) // A shorter one is fine.
	line, _, _ := bytes.Cut(start[:n], []byte("\n"))
	return bytes.HasPrefix(line, []byte("#!")) && bytes.HasSuffix(bytes.TrimSpace(line), []byte("sh"))
}

// packageOf is the folder of the Node package that a file is in, or the file itself.
func packageOf(file string) string {
	for folder := file; filepath.Dir(folder) != folder; folder = filepath.Dir(folder) {
		parent := filepath.Dir(folder)
		if strings.HasPrefix(filepath.Base(parent), "@") {
			parent = filepath.Dir(parent)
		}
		if filepath.Base(parent) == "node_modules" {
			return folder
		}
	}
	return file
}

// partsOfPython are what a folder of Python has besides its library. Other programs can be in the same folder, as with conda.
var (
	partsOfPython   = []string{"include/python*", "lib/lib*.dylib", "lib/lib*.so*"}
	programOfPython = regexp.MustCompile(`^python(\d+(\.\d+)?t?)?(-config)?$`)
	// partsForAll are the packages that each Python has.
	partsForAll = []string{"pip", "setuptools"}
)

// addPython gives the runs the python that the packages of the project use, or else the one on the PATH, without the
// packages that it has for all projects. Python lists the folder of its library, and one that is only open in parts can't
// be listed on a Mac, so the runs get a copy.
func (s *Supplies) addPython(ctx context.Context, home, name, skill string) error {
	programs, withOthers := []string{}, false
	for _, folder := range s.Packages {
		if about, err := os.ReadFile(filepath.Join(s.at(folder), "pyvenv.cfg")); err == nil && withSystem.Match(about) { //nolint:gosec // G304: in the copy.
			withOthers = true
		}
		if program, _ := pythonOf(filepath.Join(s.project, filepath.FromSlash(folder))); program != "" && !slices.Contains(programs, program) {
			programs = append(programs, program)
		}
	}
	if len(programs) == 0 {
		withOthers = true
		programs = append(programs, ask(ctx, s.project, "python3", "-I", "-S", "-c", "import os, sys; print(os.path.realpath(sys.executable))"))
	}
	if withOthers {
		for _, place := range []string{".local/lib/python3*/site-packages", "Library/Python/3*/lib/python/site-packages"} {
			s.missOthers(filepath.Join(home, filepath.FromSlash(place)))
		}
	}
	for i, program := range programs {
		if !filepath.IsAbs(program) || !isIn(home, program) { // Any other place is open already.
			continue
		}
		root := filepath.Dir(filepath.Dir(program))
		if strings.Contains(root, ".framework/") { // Such a Python looks for itself in its first place.
			s.Missing = append(s.Missing, "Python: it is a framework in the home folder, "+root)
			continue
		}
		to := filepath.Join(s.folder, "python", strconv.Itoa(i+1))
		isThere, err := copyPython(ctx, root, to)
		if err == nil && !isThere {
			err = errors.New("its library is not where Python has it")
		}
		cleaned := &contents{}
		if err == nil {
			cleaned, err = clean(ctx, to, name, skill)
		}
		if err != nil {
			s.Missing = append(s.Missing, fmt.Sprintf("Python, %s: %v", root, err))
			if err := errors.Join(ctx.Err(), takeAway(to)); err != nil {
				return err
			}
			continue
		}
		s.note("the packages of Python", cleaned)
		if withOthers {
			s.missOthers(filepath.Join(root, "lib", "python3*", "site-packages"))
		}
		libraries, _ := filepath.Glob(filepath.Join(root, "lib", "libpython*")) // The pattern is a good one.
		s.openIn(home, libraries...)                                            // The program can name it by its first place.
		bin := filepath.Join(to, "bin")
		s.pythons[program] = filepath.Join(bin, filepath.Base(program))
		s.Open, s.About, s.Programs = append(s.Open, to), append(s.About, root), append(s.Programs, bin)
	}
	return nil
}

// withSystem is in the pyvenv.cfg of packages that also use those of the Python itself.
var withSystem = regexp.MustCompile(`(?mi)^include-system-site-packages\s*=\s*true`)

// missOthers notes the folders of Python packages, given by a pattern, that have more than each Python has.
func (s *Supplies) missOthers(pattern string) {
	folders, _ := filepath.Glob(pattern) // The pattern is a good one.
	for _, folder := range folders {
		abouts, _ := filepath.Glob(filepath.Join(folder, "*.dist-info"))
		if slices.ContainsFunc(abouts, func(about string) bool {
			name, _, _ := strings.Cut(filepath.Base(about), "-")
			return !slices.Contains(append([]string{"wheel"}, partsForAll...), name)
		}) {
			s.Missing = append(s.Missing, "the Python packages in "+folder+": they can be of all your projects. Those in a .venv of the project would be there")
		}
	}
}

// copyPython makes a folder with the parts of a Python. It is false for a folder that has none.
func copyPython(ctx context.Context, root, to string) (isThere bool, err error) {
	libraries, err := filepath.Glob(filepath.Join(root, "lib", "python3*", "os.py"))
	if err != nil || len(libraries) == 0 {
		return false, err
	}
	places := []string{}
	for _, part := range partsOfPython {
		found, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(part)))
		if err != nil {
			return false, err
		}
		places = append(places, found...)
	}
	add := func(folder string, wants func(name string) bool) error {
		entries, err := os.ReadDir(folder)
		for _, entry := range entries {
			if wants(entry.Name()) {
				places = append(places, filepath.Join(folder, entry.Name()))
			}
		}
		return err
	}
	if err := add(filepath.Join(root, "bin"), programOfPython.MatchString); err != nil {
		return false, err
	}
	for _, library := range libraries {
		library = filepath.Dir(library)
		if err := add(library, func(name string) bool { return name != "site-packages" && name != "dist-packages" }); err != nil {
			return false, err
		}
		for _, name := range partsForAll {
			places = append(places, filepath.Join(library, "site-packages", name))
		}
	}
	for _, place := range places {
		name, err := filepath.Rel(root, place)
		if err != nil {
			return false, err
		}
		if err := supply(ctx, place, filepath.Join(to, name)); err != nil {
			return false, err
		}
	}
	return true, nil
}

// ownActivate takes the place of the files that put Python packages first on the PATH. People write their keys into
// those. The names of other shells go away.
const ownActivate = `# Use it with "source".
VIRTUAL_ENV=%s
export VIRTUAL_ENV
_OLD_VIRTUAL_PATH="$PATH"
PATH="$VIRTUAL_ENV/bin:$PATH"
export PATH
unset PYTHONHOME
deactivate () {
	PATH="$_OLD_VIRTUAL_PATH"
	export PATH
	unset VIRTUAL_ENV _OLD_VIRTUAL_PATH
	unset -f deactivate
}
`

var activates = regexp.MustCompile(`(?i)^(activate.*|(pre|post)(de)?activate.*)$`)

// withoutActivate takes these files out of a copy of Python packages. movePython writes a plain one.
func withoutActivate(to string) error {
	if _, err := os.Lstat(filepath.Join(to, "pyvenv.cfg")); errors.Is(err, fs.ErrNotExist) {
		return nil // Of another language.
	}
	bin := filepath.Join(to, "bin")
	entries, err := os.ReadDir(bin)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if activates.MatchString(entry.Name()) {
			if err := takeOut(filepath.Join(bin, entry.Name())); err != nil {
				return err
			}
		}
	}
	return nil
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
// with a password. It is false when they were open before.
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
		for _, place := range open {
			if !slices.Contains(s.Open, place) {
				s.Open, isAny = append(s.Open, place), true
			}
		}
	}
	return isAny
}

// signInFile is for the files with a password or a key in the folders of these tools. It has fewer names than secretName:
// the certificates of a package end with .pem, and its code can have a file about secrets.
var signInFile = regexp.MustCompile(`(?i)^(` + signIns + `|\.yarnrc(\.yml)?|credentials(\.(json|toml|ya?ml|ini))?)$`)

// tokenFile can have the tokens of a sign-in, or the colors of a design. inTokenFile is for the first.
var (
	tokenFile   = regexp.MustCompile(`(?i)^tokens?\.json$`)
	inTokenFile = regexp.MustCompile(`(?i)(access|refresh|id|auth|api|session|bearer)[_-]?(token|key)|"(secret|password)"`)
)

func hasSignInName(name string) bool {
	return signInFile.MatchString(name) && !example.MatchString(name) && !isCodeAbout(name)
}

// isSignIn says it for a file that is there. Only a small one can be a text of a person.
func isSignIn(place string) bool {
	name := filepath.Base(place)
	if hasSignInName(name) {
		return true
	}
	info, err := os.Stat(place)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return false
	}
	text, err := os.ReadFile(place) //nolint:gosec // G304: of a program of the person.
	return err != nil || tokenFile.MatchString(name) && inTokenFile.Match(text) || !bytes.Equal(withoutTokens(text), text)
}

// withoutSecrets are the parts of a folder that have no such file, or the folder itself. An open folder wins over a
// closed file in it, so there is no other way to leave one out.
func withoutSecrets(folder string) []string {
	entries, err := os.ReadDir(folder)
	if err != nil {
		if info, err := os.Stat(folder); err == nil && info.Mode().IsRegular() && !isSignIn(folder) {
			return []string{folder}
		}
		return nil
	}
	parts, isWhole := []string{}, true
	for _, entry := range entries {
		place := filepath.Join(folder, entry.Name())
		if !entry.IsDir() {
			if isSignIn(place) {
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
		if err == nil {
			err = withoutActivate(to)
		}
		if err != nil {
			if err := errors.Join(ctx.Err(), takeAway(to)); err != nil {
				return err
			}
			s.Missing = append(s.Missing, fmt.Sprintf("%s: %v", folder, err))
			continue
		}
		s.findPrivate(to)
		size += more
		s.note(folder, cleaned)
		s.missParts(folder, len(s.leadOut(folder, cleaned.links)), "links that lead out of the project")
		s.Packages, s.About = append(s.Packages, folder), append(s.About, folder)
	}
	return nil
}

var (
	// aboutPackages are the files where package managers write the address that a package came from.
	aboutPackages = []string{"package.json", ".package-lock.json", ".yarn-integrity", ".yarn-state.yml", ".modules.yaml", "lock.yaml", "direct_url.json"}
	inAddress     = regexp.MustCompile(`://[^/\s"'@]+@`)
	token         = regexp.MustCompile(`^(?:` + tokenForms + `)`)
	privateKey    = []byte("PRIVATE KEY-----")
	// wholeKey is for a real key. The descriptions of many programs have only its first line.
	wholeKey = regexp.MustCompile(`BEGIN [A-Z0-9 ]*PRIVATE KEY-{5}(?:[^-]|-[^-]){0,200}?[A-Za-z0-9+/]{40}`)
	// inKey has a text from the first line of a key to the last line of one.
	inKey = regexp.MustCompile(`(?s)BEGIN [A-Z0-9 ]*PRIVATE KEY-{5}.*?-{5}END [A-Z0-9 ]*PRIVATE KEY`)
	// code can have a key for its tests, and nothing works without it.
	code = regexp.MustCompile(`\.([cm]?[jt]sx?|vue|svelte|astro|html?|s?css|pyi?|go|map|rs|c|h|cc|hh|cpp|hpp|mm?|cs|swift|java|kts?|scala|dart|exs?|rb|php|lua|sql|(ba)?sh)$`)
	// compiled is what Python makes of its code, with each text in it. It makes it again. The code can have changed since.
	compiled = regexp.MustCompile(`(^|/)__pycache__(/|$)|\.py[co]$`)
	// caches are folders where tools for Node and Python keep what they made of code, beside the packages. In a package it
	// can be a part of it, such as dist/.vite.
	caches = regexp.MustCompile(`^\.(cache|parcel-cache|turbo|vite|vite-temp|vitest|mypy_cache|pytest_cache|ruff_cache)$`)
	// packed can have no zero at its start.
	packed = regexp.MustCompile(`\.(t?gz|zip|whl|egg|jar|pyz|pex)$`)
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
	[]byte("AKIA"), []byte("ghp_"), []byte("gho_"), []byte("ghu_"), []byte("ghs_"), []byte("ghr_"), []byte("github_pat_"), []byte("xoxa-"),
	[]byte("xoxb-"), []byte("xoxp-"), []byte("xoxr-"), []byte("glpat-"), []byte("npm_"), []byte("hf_"), []byte("pypi-"), []byte("AIza"),
	[]byte("sk-"), []byte("sk_live_"), []byte("rk_live_"), []byte("eyJ"),
}

// longestToken is room for the longest one, a JWT.
const longestToken = 8 << 10

// place is a part of a text.
type place struct{ from, to int }

// findTokens finds the common keys in a text, or in a program, where more looks like one. In both a key directly after a
// letter is not found: the names in programs, such as highs_getBasisSolve, have the start of a key in them.
func findTokens(text []byte, inProgram bool) (places []place) {
	for _, start := range tokenStarts {
		for at := 0; ; {
			next := bytes.Index(text[at:], start)
			if next < 0 {
				break
			}
			from := at + next
			at = from + len(start)
			if from > 0 && isWordByte(text[from-1]) && !escape.Match(text[max(0, from-3):from]) {
				continue
			}
			found := token.FindIndex(text[from:min(len(text), from+longestToken)])
			// Without a number it is a name in CSS, or words that follow each other in a program, such as the names of letters.
			isSure := !inProgram && !bytes.HasPrefix(start, []byte("sk-"))
			if len(found) == 2 && (isSure || bytes.ContainsAny(text[from:from+found[1]], "0123456789")) &&
				!bytes.HasSuffix(text[from:from+found[1]], []byte("EXAMPLE")) { // The one in all texts about AWS.
				at = from + found[1]
				places = append(places, place{from, at})
			}
		}
	}
	return places
}

// withoutTokens puts an x in the place of each common key.
func withoutTokens(text []byte) []byte {
	places := findTokens(text, false)
	if len(places) == 0 {
		return text
	}
	slices.SortFunc(places, func(a, b place) int { return cmp.Compare(a.from, b.from) })
	cleaned, end := make([]byte, 0, len(text)), 0
	for _, is := range places {
		if is.from >= end { // Not in the one before.
			cleaned, end = append(append(cleaned, text[end:is.from]...), 'x'), is.to
		}
	}
	return append(cleaned, text[end:]...)
}

// escape is a sign that a text writes with letters, such as the end of a line in JSON or an = in an address.
var escape = regexp.MustCompile(`(\\[nrt]|%[0-9A-Fa-f]{2})$`)

func isWordByte(b byte) bool {
	return '0' <= b && b <= '9' || 'A' <= b && b <= 'Z' || 'a' <= b && b <= 'z'
}

// withoutKeys puts an x between the first and the last line of each private key. Code can also have these two lines
// alone, and then nothing between them is a key.
func withoutKeys(text []byte) []byte {
	return inKey.ReplaceAllFunc(text, func(found []byte) []byte {
		at := bytes.LastIndex(found, []byte("BEGIN ")) // Of the last one that begins there.
		if !wholeKey.Match(found[at:]) {
			return found
		}
		from, to := at+bytes.Index(found[at:], privateKey)+len(privateKey), bytes.LastIndex(found, []byte("-----END"))
		return slices.Concat(found[:from], []byte("x"), found[to:])
	})
}

// mostRead is how much of a file is read to look for keys, also when it is packed.
const mostRead = 64 << 20

// isProgram says if a file is no text.
func isProgram(text []byte) bool { return bytes.IndexByte(text[:min(8000, len(text))], 0) >= 0 }

// hasKeyInside looks for keys in a file that is no text. Programs keep the texts of their source, and so do archives.
// Nothing can be taken out of such a file.
func hasKeyInside(file []byte) bool {
	const deepest = 2 // An archive in an archive.
	return hasKeyIn(file, &io.LimitedReader{N: mostRead}, deepest)
}

// hasKeyIn unpacks with left, which has how much may still be read: a small archive can have a very large text.
func hasKeyIn(file []byte, left *io.LimitedReader, depth int) bool {
	if len(findTokens(file, true)) > 0 {
		return true
	}
	if depth == 0 {
		return false
	}
	has := func(name string, part io.Reader) bool {
		left.R = part
		text, _ := io.ReadAll(left) // Of a broken one, what can be read.
		return hasKey(name, text) || hasKeyIn(text, left, depth-1)
	}
	if bytes.HasPrefix(file, []byte("\x1f\x8b")) {
		part, err := gzip.NewReader(bytes.NewReader(file))
		return err == nil && has("", part)
	}
	archive, err := zip.NewReader(bytes.NewReader(file), int64(len(file))) // Its start can be a program.
	return err == nil && slices.ContainsFunc(archive.File, func(part *zip.File) bool {
		if hasSignInName(slashed.Base(part.Name)) {
			return true
		}
		text, err := part.Open()
		if err != nil {
			return false
		}
		defer func() { _ = text.Close() }()
		return has(part.Name, text)
	})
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
const ofSkill = "text of the skill, which the side without it must not see"

// note keeps what clean saw in a folder of packages.
func (s *Supplies) note(folder string, cleaned *contents) {
	s.Known = append(s.Known, cleaned.known...)
	s.missParts(folder, len(cleaned.skill), ofSkill)
	s.missParts(folder, len(cleaned.secret), canHaveKey)
}

// missParts notes how many files and folders of the packages the runs do not get. Their paths are long and tell a person
// nothing.
func (s *Supplies) missParts(folder string, n int, why string) {
	if n > 0 {
		s.Missing = append(s.Missing, fmt.Sprintf("%d %s in %s, because of %s", n, map[bool]string{true: "file or folder", false: "files or folders"}[n == 1], folder, why))
	}
}

// canHaveKey is why such a file is missing.
const canHaveKey = "names or texts that can belong to a password or a key"

// contents are what clean saw.
type contents struct {
	// secret has the files that it took away because of a password or a key.
	secret []string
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
		if compiled.MatchString(entry.Name()) || entry.IsDir() && caches.MatchString(entry.Name()) && (place == entry.Name() || filepath.Base(filepath.Dir(place)) == "node_modules") {
			if source := strings.TrimSuffix(path, filepath.Ext(path)) + ".py"; !entry.IsDir() {
				if _, err := os.Lstat(source); err != nil { // Then it was the only one.
					c.secret = append(c.secret, filepath.ToSlash(place))
				}
			}
			if err := takeOut(path); err != nil {
				return err
			}
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Name() == ".git" || hasSignInName(entry.Name()) && !entry.IsDir() || isSkill {
			if isSkill {
				c.skill = append(c.skill, filepath.ToSlash(place))
			} else if !entry.IsDir() && entry.Name() != ".git" {
				c.secret = append(c.secret, filepath.ToSlash(place))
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
		if info.Size() > mostRead {
			return nil
		}
		text, err := os.ReadFile(path) //nolint:gosec // G304: in the copy.
		if err != nil {
			return err
		}
		if isProgram(text) || packed.MatchString(entry.Name()) {
			if hasKeyInside(text) {
				c.secret = append(c.secret, filepath.ToSlash(place))
				return takeOut(path)
			}
			return nil
		}
		if hasKey(entry.Name(), text) || tokenFile.MatchString(entry.Name()) && inTokenFile.Match(text) {
			c.secret = append(c.secret, filepath.ToSlash(place))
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
		return rewrite(path, cleaned, info.Mode().Perm())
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
	return rewrite(path, head, info.Mode().Perm())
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

// Complete puts the files of Sums that Git has into a copy of the project, as part of the commit that it begins with. So
// nobody takes them for a change of the agent. Fill does it too: this is for a copy that a run is compared with.
func (s *Supplies) Complete(ctx context.Context, folder string) error {
	ofGit, err := s.sumsOfGit(ctx, folder)
	if err != nil || len(ofGit) == 0 {
		return err
	}
	for _, name := range ofGit {
		if err := os.WriteFile(filepath.Join(folder, filepath.FromSlash(name)), s.Sums[name], 0o600); err != nil {
			return err
		}
	}
	for _, args := range [][]string{append([]string{"--literal-pathspecs", "add", "--"}, ofGit...), {"commit", "-q", "--amend", "--no-edit", "--allow-empty"}} {
		if _, err := git(ctx, folder, args...); err != nil {
			return fmt.Errorf("add the lines of go.work.sum to the copy: %w", err)
		}
	}
	return nil
}

func (s *Supplies) sumsOfGit(ctx context.Context, folder string) ([]string, error) {
	if len(s.Sums) == 0 {
		return nil, nil
	}
	names, err := git(ctx, folder, "ls-files", "-z")
	if err != nil {
		return nil, err
	}
	all := strings.Split(string(names), "\x00")
	return slices.DeleteFunc(slices.Sorted(maps.Keys(s.Sums)), func(name string) bool { return !slices.Contains(all, name) }), nil
}

// Fill puts the packages of the project into a copy of it. Git ignores them there, as in the project.
func (s *Supplies) Fill(ctx context.Context, folder string) error {
	if len(s.Packages)+len(s.Sums) == 0 {
		return nil
	}
	ofGit, err := s.sumsOfGit(ctx, folder)
	if err != nil {
		return err
	}
	if err := s.Complete(ctx, folder); err != nil {
		return err
	}
	rules := ""
	for _, name := range slices.Sorted(maps.Keys(s.Sums)) {
		if slices.Contains(ofGit, name) {
			continue
		}
		if err := os.WriteFile(filepath.Join(folder, filepath.FromSlash(name)), s.Sums[name], 0o600); err != nil {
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
		if err := s.movePython(name, folder); err != nil {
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
func (s *Supplies) movePython(name, to string) error {
	from := s.project
	program, _ := pythonOf(filepath.Join(from, filepath.FromSlash(name)))
	if program == "" {
		return nil
	}
	program = cmp.Or(s.pythons[program], program)
	packages := filepath.Join(to, filepath.FromSlash(name))
	bin, about := filepath.Join(packages, "bin"), filepath.Join(packages, "pyvenv.cfg")
	text, err := os.ReadFile(about) //nolint:gosec // G304: in the copy.
	if err != nil {
		return err
	}
	text = pythonHome.ReplaceAllLiteral(text, []byte("home = "+filepath.Dir(program)))
	if err := rewrite(about, text, 0o600); err != nil {
		return err
	}
	quoted := "'" + strings.ReplaceAll(packages, "'", `'\''`) + "'"
	if err := rewrite(filepath.Join(bin, "activate"), fmt.Appendf(nil, ownActivate, quoted), 0o600); err != nil {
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
		return rewrite(path, bytes.ReplaceAll(text, []byte(from), []byte(to)), info.Mode().Perm())
	})
}

// rewrite puts a new file in the place of one in a copy, which can be closed for writing.
func rewrite(path string, text []byte, mode fs.FileMode) error {
	if err := takeOut(path); err != nil {
		return err
	}
	return os.WriteFile(path, text, mode) //nolint:gosec // G306: as it was.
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
	if cloneTree(from, to) == nil || os.Link(from, to) == nil {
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
	if os.RemoveAll(folder) == nil { // Most have no closed folder, and the walk takes as long as this.
		return nil
	}
	_ = filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if entry != nil && entry.IsDir() && err == nil { // It comes here before its files are read.
			_ = os.Chmod(path, 0o700) //nolint:gosec // G302: a folder needs the x.
		}
		return nil
	})
	return os.RemoveAll(folder)
}
