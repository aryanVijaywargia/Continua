package coding

import (
	"cmp"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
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

// projectFolder returns the folder that stands for the project of a folder: the main copy of
// the Git repository that it is in, else the folder itself, and "" for a home folder, where a
// session is about no project. It reports false when the folder is not on this machine any
// more, and then says only what the path does.
func projectFolder(folder string) (project string, there bool) {
	if isHome(folder) {
		return "", true
	}
	if info, err := os.Stat(folder); err != nil || !info.IsDir() {
		return folder, false
	}
	// A home folder can be a repository too, of settings, and the projects in it are no part of
	// that one.
	for at := folder; !isHome(at) && at != filepath.Dir(at); at = filepath.Dir(at) {
		info, err := os.Stat(filepath.Join(at, ".git"))
		if err != nil {
			continue
		}
		if info.IsDir() {
			return at, true
		}
		return cmp.Or(mainCopy(at), at), true
	}
	return folder, true
}

func isHome(folder string) bool {
	folder = path.Clean(folder)
	home, err := os.UserHomeDir()
	return folder == "/" || homeFolder.MatchString(folder) || err == nil && folder == filepath.Clean(home)
}

// mainCopy returns the folder of the repository that this one is a worktree of, or "" when it is
// none. A worktree has a file .git that names its part of the repository, and that part names
// the whole. A submodule has such a file too, but its part is a repository of its own.
func mainCopy(folder string) string {
	link, err := os.ReadFile(filepath.Join(folder, ".git"))
	if err != nil {
		return ""
	}
	part, ok := strings.CutPrefix(strings.TrimSpace(string(link)), "gitdir:")
	if !ok {
		return ""
	}
	part = within(folder, strings.TrimSpace(part))
	common, err := os.ReadFile(filepath.Join(part, "commondir"))
	if err != nil {
		return ""
	}
	whole := within(part, strings.TrimSpace(string(common)))
	main := whole
	if strings.HasPrefix(filepath.Base(whole), ".") { // .git, or a bare one that is hidden, such as .bare.
		main = filepath.Dir(whole)
	}
	if info, err := os.Stat(main); err != nil || !info.IsDir() || isHome(main) {
		return ""
	}
	return main
}

// within returns a path that is relative to a folder, or absolute.
func within(folder, name string) string {
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	return filepath.Join(folder, name)
}
