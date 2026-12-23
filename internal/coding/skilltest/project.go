package skilltest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
)

// Copied says what a copy has.
type Copied struct {
	Files int
	// LeftOut are files of the project that the copy does not have, because they can hold a secret or lead out
	// of the project. Show them to the person: a task that needs one fails on both sides. The skill that was left
	// out on purpose is not in it.
	LeftOut []string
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
		isThere, err := copyFile(project, folder, name, without)
		if err != nil {
			return nil, fmt.Errorf("copy %s: %w", name, err)
		}
		if isThere {
			done.Files++
		} else {
			done.LeftOut = append(done.LeftOut, name)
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
		found := 0
		for _, line := range lines {
			if bytes.Contains(text, []byte(line)) {
				found++
			}
		}
		if found >= min(2, len(lines)) {
			name, _ := filepath.Rel(folder, path)
			return fmt.Errorf("%w: %s has the text of the skill too", ErrLock, name)
		}
		return nil
	})
}

// filesIn are the files in one place of the project, by their names in it.
func filesIn(project, place string) (names []string, err error) {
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
	// secretName is for files that hold a password or a key by their name. An example of one does not.
	secretName = regexp.MustCompile(`(?i)(^|/)(\.env(\..*|rc(\..*)?|s/.*)?|[^/]*\.env(\.local)?|\.npmrc|\.netrc|\.pypirc|\.git-credentials|\.pgpass|\.docker/config\.json|(auth|tokens?)\.json|\.aws/.*|\.kube/.*|` +
		`settings\.local\.json|\.mcp\.json|id_(rsa|dsa|ecdsa|ed25519)[^/]*|kubeconfig[^/]*|[^/]*\.(pem|key|p12|pfx|keystore|jks|kdbx|tfvars|tfstate|tfstate\.backup)|` +
		`[^/]*(credentials?|secrets?|service[-_]?account)[^/]*\.(json|ya?ml|toml|ini|txt)|htpasswd|\.htpasswd)$`)
	example = regexp.MustCompile(`(?i)\.(example|sample|template|dist)$`)
	// secretText is for the forms of common keys, in a file of any name.
	secretText = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----|\bAKIA[0-9A-Z]{16}\b|\bgh[pousr]_[A-Za-z0-9]{36}|\bgithub_pat_\w{40}|` +
		`\bsk-ant-[\w-]{30}|\bxox[abpr]-[\w-]{20}|\bglpat-[\w-]{20}`)
)

func hasSecretName(name string) bool {
	return secretName.MatchString(name) && !example.MatchString(name)
}

// copyFile copies one file. It is false for a file that stays out.
func copyFile(project, folder, name, without string) (bool, error) {
	from, to := filepath.Join(project, filepath.FromSlash(name)), filepath.Join(folder, filepath.FromSlash(name))
	info, err := os.Lstat(from)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil // Deleted, but not in a commit yet.
	}
	if err != nil {
		return false, err
	}
	if hasSecretName(name) || info.IsDir() { // Git lists a folder for a repository in the repository.
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return false, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return copyLink(project, from, to, without)
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	source, err := os.Open(from) //nolint:gosec // G304: a file that Git lists in the project of the person.
	if err != nil {
		return false, err
	}
	defer func() { _ = source.Close() }()
	start, err := io.ReadAll(io.LimitReader(source, 1<<20)) // A key is in a small file or at the top of one.
	if err != nil || secretText.Match(start) {
		return false, err
	}
	target, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()|0o600) //nolint:gosec // G304: in the new folder.
	if err != nil {
		return false, err
	}
	_, err = io.Copy(target, io.MultiReader(bytes.NewReader(start), source))
	return true, errors.Join(err, target.Close())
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

// State is a mark of the branch, the commit and the changes in a repository. When it is another one after a
// run, something reached the real project, or the person worked in it.
func State(ctx context.Context, project string) (string, error) {
	sum := sha256.New()
	for _, args := range [][]string{
		{"for-each-ref"}, {"rev-parse", "--symbolic-full-name", "HEAD"},
		{"status", "--porcelain=v2", "-z", "--untracked-files=all"}, {"diff", "HEAD", "--no-ext-diff", "--no-textconv"},
	} {
		out, err := git(ctx, project, args...)
		if err != nil {
			return "", fmt.Errorf("read the state of the project: %w", err)
		}
		_, _ = fmt.Fprintf(sum, "%d\n%s", len(out), out)
	}
	others, err := git(ctx, project, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return "", fmt.Errorf("read the state of the project: %w", err)
	}
	for name := range strings.SplitSeq(string(others), "\x00") { // Git does not say when their text changes.
		if info, err := os.Lstat(filepath.Join(project, filepath.FromSlash(name))); err == nil && name != "" {
			_, _ = fmt.Fprintf(sum, "%s\n%d\n%d\n", name, info.Size(), info.ModTime().UnixNano())
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// Ignored says which of these names the ignore rules of a project leave out. It asks Git in the project, never in the
// copy of a run. A name that Git refuses is not ignored, such as one below a folder that is a link in the project.
func Ignored(ctx context.Context, project string, names []string) (map[string]bool, error) {
	ignored := map[string]bool{}
	if len(names) == 0 {
		return ignored, nil
	}
	root, err := os.OpenRoot(project)
	if err != nil {
		return nil, fmt.Errorf("open the project: %w", err)
	}
	defer func() { _ = root.Close() }()
	names = slices.DeleteFunc(slices.Clone(names), func(name string) bool { return isBelowLink(root, name) })
	cmd := gitCommand(ctx, project, "check-ignore", "--no-index", "-z", "--stdin")
	var list strings.Builder
	for _, name := range names { // A colon at the start of a name would have a meaning for Git.
		list.WriteString("./" + name + "\x00")
	}
	cmd.Stdin = strings.NewReader(list.String())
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
			ignored[strings.TrimPrefix(name, "./")] = true
		}
	}
	return ignored, nil
}

func isBelowLink(root *os.Root, name string) bool {
	for i, r := range name {
		if r != '/' {
			continue
		}
		info, err := root.Lstat(filepath.FromSlash(name[:i]))
		if err != nil {
			return false // Nothing is there, so nothing below it either.
		}
		if !info.IsDir() {
			return true
		}
	}
	return false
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
