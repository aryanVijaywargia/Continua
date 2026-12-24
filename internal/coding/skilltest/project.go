package skilltest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
)

// Copied says what a copy has.
type Copied struct {
	Files int
	// LeftOut are files of the project that the copy does not have, because they can hold a secret or lead out
	// of the project. Show them to the person: a task that needs one fails on both sides. The skill that was left
	// out on purpose is not in it.
	LeftOut []string
	// Cleaned are files with code in which an x is in the place of each key.
	Cleaned []string
}

// setup is what the agent of the person reads in a project, also when Git ignores it.
var setup = []string{
	"CLAUDE.local.md", ".claude/CLAUDE.md", ".claude/skills", ".claude/rules", ".claude/agents", ".claude/commands",
}

// Copy makes a copy of a project as it is on the disk now, a Git repository of its own with one commit: no
// history, no remote and no hooks. Without the skill named here nothing of it is in the copy. Switching a skill
// off is not enough, because agents find its file and read it. The folder must not exist.
func Copy(ctx context.Context, project, folder, without string) (*Copied, error) {
	listed, err := git(ctx, project, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return nil, fmt.Errorf("list the files of the project, which must be a Git repository: %w", err)
	}
	names := strings.Split(strings.TrimRight(string(listed), "\x00"), "\x00")
	for _, place := range setup {
		more, walkErr := filesIn(project, place)
		if walkErr != nil {
			return nil, walkErr
		}
		names = append(names, more...)
	}
	slices.Sort(names)
	if err := os.MkdirAll(filepath.Dir(folder), 0o700); err != nil {
		return nil, fmt.Errorf("make the folder of the copies: %w", err)
	}
	if err := os.Mkdir(folder, 0o700); err != nil {
		return nil, fmt.Errorf("make the folder of the copy: %w", err)
	}
	done := &Copied{}
	places := placesOf(project, without)
	for _, name := range slices.Compact(names) {
		if name == "" || without != "" && (isOfSkill(name, without) || slices.ContainsFunc(places, func(place string) bool {
			return name == place || strings.HasPrefix(name, place+"/")
		})) {
			continue
		}
		isThere, isCleaned, err := copyFile(project, folder, name, without)
		if err != nil {
			return nil, fmt.Errorf("copy %s: %w", name, err)
		}
		if isThere {
			done.Files++
		} else {
			done.LeftOut = append(done.LeftOut, name)
		}
		if isCleaned {
			done.Cleaned = append(done.Cleaned, name)
		}
	}
	if without != "" {
		if err := checkGone(project, folder, places); err != nil {
			return nil, err
		}
	}
	return done, commit(ctx, folder)
}

// placesOf are the folders of the project where the files of the skill really are: a skill can be a link to them.
func placesOf(project, skill string) (places []string) {
	root, err := filepath.EvalSymlinks(project)
	if err != nil || skill == "" {
		return nil
	}
	for _, folder := range []string{".claude", ".agents", ".codex", ".cursor", ".gemini", ".github"} {
		place, err := filepath.EvalSymlinks(filepath.Join(project, folder, "skills", skill))
		if err != nil {
			continue
		}
		if name, err := filepath.Rel(root, place); err == nil && isIn(root, place) && name != "." {
			places = append(places, filepath.ToSlash(name))
		}
	}
	return places
}

// checkGone reads the copy for the lines of the skill. A file with several of them is a copy of it with another
// name, such as in docs or in a plugin of the project.
func checkGone(project, folder string, places []string) error {
	var lines []string
	for _, place := range places {
		text, err := os.ReadFile(filepath.Join(project, filepath.FromSlash(place), "SKILL.md")) //nolint:gosec // G304: the skill of the person.
		if err == nil {
			lines = append(lines, LinesOf(string(text))...)
		}
	}
	if len(lines) == 0 {
		return nil
	}
	return filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		text, err := os.ReadFile(path) //nolint:gosec // G304: in the copy.
		if err != nil {
			return err
		}
		if hasLines(text, lines) {
			name, _ := filepath.Rel(folder, path)
			return fmt.Errorf("%w: %s has the text of the skill too", ErrLock, name)
		}
		return nil
	})
}

// filesIn are the files in one place of the project, by their names in it.
func filesIn(project, place string) (names []string, err error) {
	place = behindLink(project, place)
	err = filepath.WalkDir(filepath.Join(project, place), func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil && entry.Name() == ".git" { // Of a skill that came with git clone.
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(project, path)
		names = append(names, filepath.ToSlash(name))
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", place, err)
	}
	return names, nil
}

// behindLink is the place under its own name when its folder is a link to another one of the project, such as from
// .claude to .agents. By the name of the link its files would come twice.
func behindLink(project, place string) string {
	parent := filepath.Dir(filepath.FromSlash(place))
	if info, err := os.Lstat(filepath.Join(project, parent)); parent == "." || err != nil || info.Mode()&fs.ModeSymlink == 0 {
		return place
	}
	root, err := filepath.EvalSymlinks(project)
	if err != nil {
		return place
	}
	folder, err := filepath.EvalSymlinks(filepath.Join(project, parent))
	if err != nil || !isIn(root, folder) {
		return place
	}
	name, err := filepath.Rel(root, folder)
	if err != nil {
		return place
	}
	return filepath.ToSlash(filepath.Join(name, filepath.Base(place)))
}

// isOfSkill says if a file belongs to the skill, also to its copy for another agent, such as
// .agents/skills/name, or to a command of its name.
func isOfSkill(name, skill string) bool {
	parts := strings.Split(name, "/")
	for i := 1; i < len(parts); i++ {
		if parts[i-1] == "skills" && strings.EqualFold(parts[i], skill) {
			return true
		}
	}
	return slices.Contains(parts, "commands") && strings.EqualFold(parts[len(parts)-1], skill+".md")
}

var (
	// signIns are the names of files with a password or a key, in a project and in its packages alike.
	signIns = `\.env(\..*|rc(\..*)?)?|\.?npmrc|pip\.(conf|ini)|\.condarc|[._]netrc|\.pypirc|\.git-credentials|\.pgpass|auth\.json|` +
		`settings\.local\.json|\.mcp\.json|id_(rsa|dsa|ecdsa|ed25519)[^/]*|kubeconfig[^/]*|\.?htpasswd|[^/]*\.(p12|pfx|keystore|jks|kdbx|tfvars|tfstate(\.backup)?)`
	// secretName is for files that hold a password or a key by their name. An example of one does not.
	secretName = regexp.MustCompile(`(?i)(^|/)(` + signIns + `|\.envs/.*|[^/]*\.env(\.local)?|\.docker/config\.json|tokens?\.json|\.aws/.*|\.kube/.*|[^/]*\.(pem|key)|` +
		`[^/]*(credentials?|secrets?|service[-_]?account)[^/]*\.(json|ya?ml|toml|ini|txt))$`)
	example = regexp.MustCompile(`(?i)\.(example|sample|template|dist)$`)
	// tokenForms are the forms of common keys, in a file of any name. The last one is a JWT.
	tokenForms = `AKIA[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{36,}|github_pat_\w{40,}|` +
		`sk-(ant|proj|svcacct|admin|or-v1)-[\w-]{20,}|sk-[A-Za-z0-9]{32,}|[sr]k_live_\w{20,}|xox[abpr]-[\w-]{20,}|glpat-[\w-]{20,}|` +
		`npm_[A-Za-z0-9]{36,}|hf_[A-Za-z0-9]{30,}|pypi-[\w-]{50,}|AIza[\w-]{35}|eyJ[\w-]{10,}\.eyJ[\w-]{10,}\.[\w-]{16,}`
)

// npmAuth is how Yarn has a token in its settings. In code it can be a name.
var npmAuth = regexp.MustCompile(`npmAuth(Token|Ident)["']?\s*:\s*["']?[\w+/=.-]{8,}`)

// isCodeAbout is for code whose name begins like the one of a key, such as kubeconfig.go.
func isCodeAbout(name string) bool {
	name = strings.ToLower(filepath.Base(name))
	return (strings.HasPrefix(name, "id_") || strings.HasPrefix(name, "kubeconfig")) && code.MatchString(name)
}

// IsSecret reports whether a file with this name, with slashes, can hold a password or a key.
func IsSecret(name string) bool { return hasSecretName(filepath.ToSlash(name)) }

func hasSecretName(name string) bool {
	return secretName.MatchString(name) && !example.MatchString(name) && (!isCodeAbout(name) || strings.Contains(name, ".envs/"))
}

// copyFile copies one file. isThere is false for a file that stays out, and isCleaned for one without keys.
func copyFile(project, folder, name, without string) (isThere, isCleaned bool, err error) {
	from, to := filepath.Join(project, filepath.FromSlash(name)), filepath.Join(folder, filepath.FromSlash(name))
	info, err := os.Lstat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return true, false, nil // Deleted, but not in a commit yet.
	}
	if err != nil {
		return false, false, err
	}
	if hasSecretName(name) || compiled.MatchString(name) || info.IsDir() { // Git lists a folder for a repository in the repository.
		return false, false, nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return false, false, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		isThere, err := copyLink(project, from, to, without)
		return isThere, false, err
	}
	if !info.Mode().IsRegular() {
		return false, false, nil
	}
	source, err := os.Open(from) //nolint:gosec // G304: a file that Git lists in the project of the person.
	if err != nil {
		return false, false, err
	}
	defer func() { _ = source.Close() }()
	most := int64(1 << 20) // A key is in a small file or at the top of one.
	if packed.MatchString(name) {
		most = mostRead // An archive has its list at the end.
	}
	start, err := io.ReadAll(io.LimitReader(source, most))
	if err != nil {
		return false, false, err
	}
	if (isProgram(start) || packed.MatchString(name)) && hasKeyInside(start) {
		return false, false, nil
	}
	isCode := code.MatchString(name)
	cleaned := withoutTokens(start)
	if isCode { // Code with a made-up key for a test is code that the rest needs.
		cleaned = withoutKeys(cleaned)
	}
	if !isCode && (bytes.Contains(start, privateKey) || npmAuth.Match(start) || !bytes.Equal(cleaned, start)) || wholeKey.Match(cleaned) {
		return false, false, nil
	}
	isCleaned = !bytes.Equal(cleaned, start)
	target, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()|0o600) //nolint:gosec // G304: in the new folder.
	if err != nil {
		return false, false, err
	}
	_, err = io.Copy(target, io.MultiReader(bytes.NewReader(cleaned), source))
	return true, isCleaned, errors.Join(err, target.Close())
}

// copyLink copies a link inside of the project. One that leads out would be a door in the lock.
func copyLink(project, from, to, without string) (bool, error) {
	target, err := os.Readlink(from)
	if err != nil {
		return false, err
	}
	if filepath.IsAbs(target) {
		return false, nil
	}
	place, err := filepath.EvalSymlinks(from)
	if err != nil {
		return false, nil //nolint:nilerr // A link to nothing: nobody misses it.
	}
	root, err := filepath.EvalSymlinks(project)
	if err != nil {
		return false, err
	}
	inside, err := filepath.Rel(root, place)
	if err != nil || !isIn(root, place) || !isIn(project, filepath.Join(filepath.Dir(from), target)) || hasSecretName(filepath.ToSlash(inside)) {
		return false, nil //nolint:nilerr // The same answer: it leads out.
	}
	if without != "" && isOfSkill(filepath.ToSlash(inside), without) {
		return true, nil // The skill by another name.
	}
	return true, os.Symlink(target, to)
}

// commit makes a repository of the copy. The agent sees the name in it, so that must not say what this is for.
func commit(ctx context.Context, folder string) error {
	for _, args := range [][]string{
		{"init", "-q", "--template="},
		{"config", "user.name", "dev"},
		{"config", "user.email", "dev@example.com"},
		{"config", "commit.gpgsign", "false"},
		{"config", "core.hooksPath", os.DevNull},
		{"add", "--all", "--force"},
		{"commit", "-q", "--allow-empty", "-m", "Start"},
	} {
		if _, err := git(ctx, folder, args...); err != nil {
			return fmt.Errorf("make a repository of the copy: %w", err)
		}
	}
	return nil
}

// largestRead is up to which size State reads a file. Of a larger one it takes the size and the time.
const largestRead = 8 << 20

// State is what a repository has now: a mark for each branch and tag, for HEAD, and for each file that is not as in
// its last commit. When Changed finds something after a run, the run reached the real project, or somebody worked in it.
func State(ctx context.Context, project string) (map[string]string, error) {
	state, err := stateOf(ctx, project)
	if err != nil {
		return nil, fmt.Errorf("read the state of the project: %w", err)
	}
	return state, nil
}

func stateOf(ctx context.Context, project string) (map[string]string, error) {
	state := map[string]string{}
	// Not those of a remote, which an editor asks for now and then.
	refs, err := git(ctx, project, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads", "refs/tags", "refs/stash")
	if err != nil {
		return nil, err
	}
	for line := range strings.Lines(string(refs)) {
		name, mark, _ := strings.Cut(strings.TrimSpace(line), " ")
		state[name] = mark
	}
	head, err := git(ctx, project, "rev-parse", "HEAD^{commit}", "--symbolic-full-name", "HEAD")
	if err != nil {
		return nil, err
	}
	state["HEAD"] = string(head)
	top, err := git(ctx, project, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	root := strings.TrimSuffix(string(top), "\n")
	// The names of this are from the top of the repository, also when the project is a folder in it.
	files, err := git(ctx, project, "status", "--porcelain=v2", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return nil, err
	}
	for entry := range strings.SplitSeq(string(files), "\x00") {
		fields := map[string]int{"1": 9, "u": 11, "?": 2}[strings.SplitN(entry, " ", 2)[0]]
		parts := strings.SplitN(entry, " ", fields)
		if fields == 0 || len(parts) != fields {
			continue
		}
		name := parts[fields-1]
		mark, err := markOf(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			return nil, err
		}
		state[name] = strings.Join(parts[:fields-1], " ") + " " + mark
	}
	return state, nil
}

// markOf is what a file has in it, without reading a large one.
func markOf(name string) (string, error) {
	info, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) { // Its folder can be a file now.
		return "gone", nil
	}
	if err != nil {
		return "", err
	}
	mark := info.Mode().String()
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(name)
		return mark + " " + target, err
	case info.Mode().IsRegular() && info.Size() <= largestRead:
		text, err := os.ReadFile(name) //nolint:gosec // G304: a file that Git lists in the project of the person.
		if err == nil {
			return fmt.Sprintf("%s %x", mark, sha256.Sum256(text)), nil
		}
	}
	return fmt.Sprintf("%s %d %d", mark, info.Size(), info.ModTime().UnixNano()), nil
}

// Changed names what is another one in the second state: files, branches, tags, or HEAD.
func Changed(before, after map[string]string) (names []string) {
	for name, mark := range before {
		if after[name] != mark {
			names = append(names, name)
		}
	}
	for name := range after {
		if _, was := before[name]; !was {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// placeName is the file in the .git folder of saved rules that says where the project is in its repository.
const placeName = "place-of-project"

// SaveRules writes the ignore rules that hold in a project into a new repository without any other file. So they stay
// the same while the person works on. Rules can be in the project, in the folders above it, and in files that Git has
// only on this computer. copied is a copy of the project.
func SaveRules(ctx context.Context, project, copied, to string) error {
	ask := func(args ...string) (string, error) {
		out, err := git(ctx, project, args...)
		return strings.TrimSuffix(string(out), "\n"), err
	}
	top, topErr := ask("rev-parse", "--show-toplevel")
	prefix, prefixErr := ask("rev-parse", "--show-prefix")
	exclude, excludeErr := ask("rev-parse", "--git-path", "info/exclude")
	if err := errors.Join(topErr, prefixErr, excludeErr); err != nil {
		return fmt.Errorf("find the ignore rules: %w", err)
	}
	if !filepath.IsAbs(exclude) {
		exclude = filepath.Join(project, exclude)
	}
	general, err := ask("config", "--type=path", "--get", "core.excludesFile")
	if err != nil || general == "" { // It is not set.
		general = filepath.Join(os.Getenv("HOME"), ".config", "git", "ignore")
	} else if !filepath.IsAbs(general) {
		general = filepath.Join(top, general)
	}
	if err := os.MkdirAll(filepath.Join(to, filepath.FromSlash(prefix)), 0o700); err != nil {
		return fmt.Errorf("save the ignore rules: %w", err)
	}
	if _, err := git(ctx, to, "init", "-q", "--template="); err != nil {
		return err
	}
	if _, err := git(ctx, to, "config", "core.excludesFile", os.DevNull); err != nil {
		return err
	}
	// The later rule wins, and the ones of this repository win over those for all.
	var here []byte
	for _, name := range []string{general, exclude} {
		text, err := os.ReadFile(name) //nolint:gosec // G304: Git reads the same files.
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("read the ignore rules: %w", err)
		}
		here = append(append(here, text...), '\n')
	}
	info := filepath.Join(to, ".git", "info")
	err = errors.Join(os.MkdirAll(info, 0o700), os.WriteFile(filepath.Join(info, "exclude"), here, 0o600),
		os.WriteFile(filepath.Join(to, ".git", placeName), []byte(prefix), 0o600))
	if err != nil {
		return fmt.Errorf("save the ignore rules: %w", err)
	}
	const name = ".gitignore"
	above := ""
	for part := range strings.SplitSeq(strings.TrimSuffix(prefix, "/"), "/") {
		if part == "" { // The project is the whole repository.
			break
		}
		if err := copyRules(filepath.Join(top, above, name), filepath.Join(to, above, name)); err != nil {
			return err
		}
		above = filepath.Join(above, part)
	}
	return filepath.WalkDir(copied, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() && entry.Name() == ".git":
			return fs.SkipDir
		case entry.IsDir() || entry.Name() != name:
			return nil
		}
		rel, err := filepath.Rel(copied, path)
		if err != nil {
			return err
		}
		return copyRules(path, filepath.Join(to, filepath.FromSlash(prefix), rel))
	})
}

// copyRules copies one file with rules. Git reads none that is a link.
func copyRules(from, to string) error {
	info, err := os.Lstat(from)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the ignore rules: %w", err)
	}
	text, err := os.ReadFile(from) //nolint:gosec // G304: as above.
	if err == nil {
		err = os.MkdirAll(filepath.Dir(to), 0o700)
	}
	if err == nil {
		err = os.WriteFile(to, text, 0o600)
	}
	if err != nil {
		return fmt.Errorf("save the ignore rules: %w", err)
	}
	return nil
}

// Ignored says which of these names in a project its rules leave out. rules is what SaveRules made. It never asks Git in
// the copy of a run.
func Ignored(ctx context.Context, rules string, names []string) (map[string]bool, error) {
	ignored := map[string]bool{}
	if len(names) == 0 {
		return ignored, nil
	}
	prefix, err := os.ReadFile(filepath.Join(rules, ".git", placeName)) //nolint:gosec // G304: made above.
	if err != nil {
		return nil, fmt.Errorf("read the ignore rules: %w", err)
	}
	place := "./" + string(prefix) // A colon at the start of a name would have a meaning for Git.
	cmd := gitCommand(ctx, rules, "check-ignore", "--no-index", "-z", "--stdin")
	cmd.Stdin = strings.NewReader(place + strings.Join(names, "\x00"+place) + "\x00")
	out, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 { // None of them.
		return ignored, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ask Git what the project ignores: %w", err)
	}
	for name := range strings.SplitSeq(string(out), "\x00") {
		if name != "" {
			ignored[strings.TrimPrefix(name, place)] = true
		}
	}
	return ignored, nil
}

// git runs Git in a folder. It has no variables of the person, such as a GIT_DIR of a hook that started this.
func git(ctx context.Context, folder string, args ...string) ([]byte, error) {
	cmd := gitCommand(ctx, folder, args...)
	var out, said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &said
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(said.String()))
	}
	return out.Bytes(), nil
}

func gitCommand(ctx context.Context, folder string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{ //nolint:gosec // G204: no shell, and the callers are above.
		"-C", folder, "-c", "core.fsmonitor=false", "-c", "core.quotePath=false",
	}, args...)...)
	for _, name := range []string{"PATH", "HOME", "TMPDIR"} {
		cmd.Env = append(cmd.Env, name+"="+os.Getenv(name))
	}
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	return cmd
}
