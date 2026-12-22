package coding

import (
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

var (
	// worktree is where agents put a second working copy of a repository, inside the first one.
	worktree = regexp.MustCompile(`/(\.claude/worktrees|\.worktrees)/[^/]+`)
	// homeFolder has worktrees of many repositories, and is none.
	homeFolder = regexp.MustCompile(`^(|/root|/(home|Users)(/[^/]+)?)$`)
)

// repositoryFolder returns the folder that stands for the repository of a session. A worktree
// inside the repository is no other one: what comes back in two worktrees came back in it. It
// looks only at the path, because a worktree is deleted after its work.
func repositoryFolder(folder string) string {
	for _, at := range worktree.FindAllStringIndex(folder, -1) {
		if repository := folder[:at[0]]; !homeFolder.MatchString(repository) {
			return repository
		}
	}
	return folder
}

const (
	// lookFor is how long an import waits for the file system to say what a folder is. A disk
	// of the network that is away can keep it for minutes.
	lookFor = 500 * time.Millisecond
	// lookAgain is how long the answer is good.
	lookAgain = time.Minute
)

// folders remembers which project each folder belongs to.
type folders struct {
	mu    sync.Mutex
	looks map[string]*look
}

type look struct {
	at   time.Time
	done chan struct{}
	// project and there are set when done is closed.
	project string
	there   bool
}

// projectOf is projectFolder that does not wait for long: without an answer the folder counts
// as one that is not there.
func (f *folders) projectOf(folder string) (project string, there bool) {
	f.mu.Lock()
	l := f.looks[folder]
	if l == nil || l.finished() && time.Since(l.at) > lookAgain {
		l = &look{at: time.Now(), done: make(chan struct{})}
		if f.looks == nil {
			f.looks = map[string]*look{}
		}
		f.looks[folder] = l
		go func() {
			defer close(l.done)
			l.project, l.there = projectFolder(folder)
		}()
	}
	f.mu.Unlock()
	timer := time.NewTimer(time.Until(l.at.Add(lookFor)))
	defer timer.Stop()
	select {
	case <-l.done:
		return l.project, l.there
	case <-timer.C:
	}
	if l.finished() { // Both were ready.
		return l.project, l.there
	}
	return folder, false
}

func (l *look) finished() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

// projectFolder returns the folder that stands for the project of a folder: the main copy of
// the Git repository that it is in, else the folder itself, and "" for a home folder, where a
// session is about no project. It reports false when the files do not say it: the folder, or the
// repository that it is a worktree of, is not on this machine any more.
func projectFolder(folder string) (project string, there bool) {
	if !filepath.IsAbs(folder) {
		return folder, false
	}
	folder = filepath.Clean(folder)
	if isHome(folder) {
		return "", true
	}
	target, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return folder, false
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		return folder, false
	}
	if target = onDisk(target); isHome(target) {
		return "", true
	}
	// A home folder can be a repository too, of settings, and the projects in it are no part of
	// that one.
	for at := target; !isHome(at) && at != filepath.Dir(at); at = filepath.Dir(at) {
		info, err := os.Stat(filepath.Join(at, ".git"))
		switch {
		case os.IsNotExist(err):
			continue
		case err != nil:
			return folder, false
		case info.IsDir():
			return at, true
		default:
			return mainCopy(at)
		}
	}
	return target, true
}

// left reports whether a folder is no part of its stored project any more, so what was done in it
// goes with it to another one. That is not so for a folder that was deleted and is something else
// now, such as a new worktree with an old name. A folder that was a project of its own always goes:
// nobody may have looked at it before.
func (f *folders) left(folder, stored string) bool {
	for at := folder; ; at = path.Dir(at) {
		if repositoryID(at) == stored {
			if at == folder || isHome(at) {
				return true
			}
			project, there := f.projectOf(at)
			if !there || project != at {
				return there
			}
			_, err := os.Stat(filepath.Join(at, ".git"))
			return os.IsNotExist(err)
		}
		if at == path.Dir(at) {
			return stored == ""
		}
	}
}

// spelled returns the path of a folder with the names that the file system lists. A Mac finds a
// folder also by a name in another case or in another form of Unicode, and it is one folder.
func spelled(folder string, list func(string) ([]os.DirEntry, error), same func(a, b string) bool) string {
	parent, name := filepath.Split(folder)
	if name == "" {
		return folder
	}
	parent = spelled(filepath.Clean(parent), list, same)
	folder = filepath.Join(parent, name)
	entries, err := list(parent)
	if err != nil || slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == name }) {
		return folder
	}
	for _, entry := range entries {
		if other := filepath.Join(parent, entry.Name()); same(folder, other) {
			return other
		}
	}
	return folder
}

func onDisk(folder string) string {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		return folder // Two names are two folders.
	}
	return spelled(folder, os.ReadDir, func(a, b string) bool {
		one, err := os.Lstat(a)
		other, otherErr := os.Lstat(b)
		return err == nil && otherErr == nil && os.SameFile(one, other)
	})
}

func isHome(folder string) bool {
	folder = path.Clean(folder)
	if folder == "/" || homeFolder.MatchString(folder) {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	if folder == filepath.Clean(home) {
		return true
	}
	target, err := filepath.EvalSymlinks(home)
	return err == nil && folder == target
}

// mainCopy returns the repository that this folder is a worktree of. A worktree has a file .git
// that names its part of the repository, and that part names the whole. A submodule has such a
// file too, but its part is a repository of its own. It reports false when that part is gone.
func mainCopy(folder string) (project string, there bool) {
	link, _ := readShort(filepath.Join(folder, ".git"))
	part, ok := strings.CutPrefix(link, "gitdir:")
	if !ok {
		return folder, true
	}
	part = within(folder, strings.TrimSpace(part))
	if _, err := os.Stat(part); err != nil {
		return folder, false
	}
	common, err := readShort(filepath.Join(part, "commondir"))
	if err != nil {
		return folder, os.IsNotExist(err)
	}
	whole, err := filepath.EvalSymlinks(within(part, common))
	if err != nil {
		return folder, false
	}
	whole = onDisk(whole)
	main := whole
	if strings.HasPrefix(filepath.Base(whole), ".") { // .git, or a bare one that is hidden, such as .bare.
		main = filepath.Dir(whole)
	}
	if isHome(main) {
		return folder, true
	}
	return main, true
}

// readShort reads a file that Git writes with one path. What has the name can be anything, also
// a pipe that never ends.
func readShort(name string) (string, error) {
	info, err := os.Stat(name)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", os.ErrInvalid
	}
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	text, err := io.ReadAll(io.LimitReader(f, 8<<10))
	return strings.TrimSpace(string(text)), err
}

// within returns a path that is relative to a folder, or absolute.
func within(folder, name string) string {
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	return filepath.Join(folder, name)
}
