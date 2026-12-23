package coding

import (
	"cmp"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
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
	// names has the name that a project goes by, for each other name of its folder.
	names map[string]string
}

type look struct {
	at   time.Time
	done chan struct{}
	// project and there are set when done is closed.
	project string
	there   bool
	// git is the repository that the folder is proven to be in, or "".
	git string
	// remote is the remoteID of git. unread is set when its config is there and can't be read.
	remote string
	unread bool
	// bare is the remoteID that a project folder without a proven repository has as a bare one.
	bare string
	// worktrees has the folders of the worktrees that the repository of the project knows, also of those
	// that were deleted without Git.
	worktrees []string
	// repository is set when the folder is a project with a proven repository.
	repository bool
	// gone is set when the file system says that there is no such folder.
	gone bool
}

// projectOf is projectFolder that does not wait for long: without an answer the folder counts
// as one that is not there.
func (f *folders) projectOf(folder string) (project string, there bool) {
	project, there = f.look(folder)
	return f.named(project), there
}

// named returns the name that a project goes by.
func (f *folders) named(project string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return cmp.Or(f.names[project], project)
}

func (f *folders) look(folder string) (project string, there bool) {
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
			if l.project, l.git, l.there = projectAndGit(folder); l.there && l.project != "" {
				var err error
				switch {
				case l.git != "":
					l.remote, err = remoteOf(l.git)
				case l.project == folder:
					l.bare, err = remoteOf(folder)
				}
				l.unread = err != nil
				if l.project == folder && l.git != "" {
					l.worktrees, l.repository = worktreesOf(folder), true
				}
			}
			_, err := os.Lstat(folder)
			l.gone = os.IsNotExist(err)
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

// remoteOf returns the remoteID of the project that a folder is in, or "".
func (f *folders) remoteOf(folder string) string {
	if l := f.lookedAt(folder); l != nil {
		return l.remote
	}
	return ""
}

// lostAddress reports whether the address that is stored for a project is not the one of its folder. A bare
// repository without a worktree has no proof, and keeps the address that its config still has when the
// project has other folders: those were its worktrees.
func (f *folders) lostAddress(project, stored string, hasOthers bool) bool {
	l := f.lookedAt(project)
	if l == nil || !l.there || l.project != project || l.remote != "" || l.unread {
		return false
	}
	return l.git != "" || !hasOthers || l.bare == "" || stored != l.bare && stored != hiddenAddress
}

// worktreesOf returns the folders of the worktrees that the repository in a project folder knows.
func (f *folders) worktreesOf(project string) []string {
	if l := f.lookedAt(project); l != nil {
		return l.worktrees
	}
	return nil
}

// isRepository reports whether a project folder is there and has a repository.
func (f *folders) isRepository(project string) bool {
	l := f.lookedAt(project)
	return l != nil && l.repository
}

// isGone reports whether there is no such folder any more. It is false when nothing says so.
func (f *folders) isGone(folder string) bool {
	l := f.lookedAt(folder)
	return l != nil && l.gone
}

// lookedAt returns nil when the file system does not answer.
func (f *folders) lookedAt(folder string) *look {
	f.look(folder)
	f.mu.Lock()
	defer f.mu.Unlock()
	if l := f.looks[folder]; l.finished() {
		return l
	}
	return nil
}

func (l *look) finished() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

// ProjectFolder returns the folder of the project that a folder of this machine is in, or "" for a
// home folder, which is in none.
func ProjectFolder(folder string) string {
	project, _ := projectFolder(repositoryFolder(folder))
	return project
}

// projectFolder returns the folder that stands for the project of a folder: the main copy of
// the Git repository that it is in, else the folder itself, and "" for a home folder, where a
// session is about no project. It reports false when the files do not say it: the folder, or the
// repository that it is a worktree of, is not on this machine any more.
func projectFolder(folder string) (project string, there bool) {
	project, _, there = projectAndGit(folder)
	return project, there
}

// projectAndGit is projectFolder that also returns the repository, the folder with its config, or "" when
// the folder is in none or nothing proves that it is.
func projectAndGit(folder string) (project, git string, there bool) {
	if !filepath.IsAbs(folder) {
		return folder, "", false
	}
	folder = filepath.Clean(folder)
	if isHome(folder) {
		return "", "", true
	}
	if chats := chatsFolder(folder); chats != "" {
		return chats, "", true
	}
	target, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return folder, "", false
	}
	if info, err := os.Stat(target); err != nil || !info.IsDir() {
		return folder, "", false
	}
	if isHome(target) {
		return "", "", true
	}
	// A home folder can be a repository too, of settings, and the projects in it are no part of
	// that one.
	for at := target; !isHome(at) && at != filepath.Dir(at); at = filepath.Dir(at) {
		info, err := os.Stat(filepath.Join(at, ".git"))
		switch {
		case os.IsNotExist(err):
			continue
		case err != nil:
			return folder, "", false
		case info.IsDir():
			return at, inside(at, filepath.Join(at, ".git")), true
		default:
			return mainCopy(at)
		}
	}
	return target, "", true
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

// learnNames says which of these project folders are one folder with two names, and takes the first
// name for all of them from now on: a Mac finds a folder also by a name in another case or in
// another form of Unicode. It never lists a parent folder to find the real name, because macOS then
// asks the user whether Continua may look into Documents.
func (f *folders) learnNames(projects []string, same func(a, b string) bool) {
	projects = slices.Compact(slices.Sorted(slices.Values(projects)))
	names := map[string]string{}
	for i, project := range projects {
		if first := slices.IndexFunc(projects[:i], func(other string) bool { return names[other] == "" && same(other, project) }); first >= 0 {
			names[project] = projects[first]
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names = names
}

func sameFolder(a, b string) bool {
	one, err := os.Stat(a)
	other, otherErr := os.Stat(b)
	return err == nil && otherErr == nil && os.SameFile(one, other)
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
//
// The file .git can come with a download and name any repository, so the folder stays a project of its own
// unless the repository knows it as a worktree too.
func mainCopy(folder string) (project, git string, there bool) {
	link, _ := readShort(filepath.Join(folder, ".git"))
	part, ok := strings.CutPrefix(link, "gitdir:")
	if !ok {
		return folder, "", true
	}
	part, err := filepath.EvalSymlinks(within(folder, strings.TrimSpace(part)))
	if err != nil {
		return folder, "", false
	}
	common, err := readShort(filepath.Join(part, "commondir"))
	if os.IsNotExist(err) {
		git = inside(folder, part) // Such as .bare, with the worktrees beside it.
		if git == "" && isSubmodule(part, folder) {
			git = part
		}
		return folder, git, true
	}
	if err != nil {
		return folder, "", false
	}
	whole, err := filepath.EvalSymlinks(within(part, common))
	if err != nil {
		return folder, "", false
	}
	if !sameFolder(filepath.Dir(part), filepath.Join(whole, "worktrees")) || !sameFolder(worktreeIn(part), folder) {
		return folder, "", true
	}
	main, git := whole, whole
	if name := filepath.Base(whole); strings.HasPrefix(name, ".") { // .git, or a bare one that is hidden, such as .bare.
		main = filepath.Dir(whole)
		if name != ".git" && name != ".bare" { // There can be more of them in one folder.
			git = ""
		}
	}
	if isHome(main) {
		return folder, git, true
	}
	return main, git, true
}

// inside returns the real path of a repository in a folder, or "" when it is somewhere else: then it is not
// proven to be the one of this folder.
func inside(folder, git string) string {
	git, err := filepath.EvalSymlinks(git)
	if err != nil || !strings.HasPrefix(git, folder+"/") {
		return ""
	}
	return git
}

// isSubmodule reports whether the config of this part of a repository leads back to the folder.
func isSubmodule(part, folder string) bool {
	for _, name := range []string{"config", "config.worktree"} { // The second one with a sparse checkout.
		config, _ := readUpTo(filepath.Join(part, name), maxConfig)
		if worktree := valueIn(config, coreHeader, "worktree"); worktree != "" {
			return sameFolder(within(part, worktree), folder)
		}
	}
	return false
}

// worktreeIn returns the folder of the worktree that this part of a repository is about, or "". Git writes
// it there when it makes, moves or repairs the worktree, but not when somebody moves the folder without Git.
func worktreeIn(part string) string {
	text, err := readShort(filepath.Join(part, "gitdir"))
	if err != nil || text == "" {
		return ""
	}
	return filepath.Dir(within(part, text))
}

// readShort reads a file that Git writes with one path.
func readShort(name string) (string, error) { return readUpTo(name, 8<<10) }

// readUpTo reads the start of a file. What has the name can be anything, also a pipe that never ends.
func readUpTo(name string, size int64) (string, error) {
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
	text, err := io.ReadAll(io.LimitReader(f, size))
	return strings.TrimSpace(string(text)), err
}

// within returns a path that is relative to a folder, or absolute.
func within(folder, name string) string {
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	return filepath.Join(folder, name)
}
