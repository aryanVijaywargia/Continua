package coding

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Checkout is the working copy in the folder of a project, for a file that somebody changes there.
type Checkout struct {
	// Branch is the open one, or "" when none is, such as after the checkout of a tag.
	Branch string
	// Worktrees is true when the repository has other working copies, which don't get the change before it is
	// committed and merged.
	Worktrees bool
}

// CheckoutIn returns the working copy in a project folder when a change there does not reach everybody at once: the
// open branch is not the main one, or there are worktrees. Without that, or when the files of Git do not say it, it
// returns nil. It starts no program.
func CheckoutIn(project string) *Checkout {
	main, git, there := projectAndGit(project)
	if !there || git == "" {
		return nil
	}
	config, err := readUpTo(filepath.Join(git, "config"), maxConfig)
	if err != nil || strings.EqualFold(valueIn(config, coreHeader, "bare"), "true") {
		return nil // The folder of a bare repository is no working copy, only its worktrees are.
	}
	head, err := readShort(filepath.Join(git, "HEAD"))
	if err != nil || head == "" {
		return nil
	}
	branch, isOpen := strings.CutPrefix(head, "ref: refs/heads/")
	switch {
	case !isOpen && strings.HasPrefix(head, "ref:"), branch == ".invalid": // The second one is for the format reftable.
		return nil
	case !isOpen:
		branch = ""
	}
	c := &Checkout{Branch: branch, Worktrees: slices.ContainsFunc(worktreesOf(main), func(folder string) bool {
		_, err := os.Stat(folder)
		return err == nil && !sameFolder(folder, main)
	})}
	if !c.Worktrees && isMainBranch(git, branch) {
		return nil
	}
	return c
}

// isMainBranch goes by what the server calls its main branch, and else by the usual names.
func isMainBranch(git, branch string) bool {
	if branch == "" {
		return false
	}
	if head, err := readShort(filepath.Join(git, "refs", "remotes", "origin", "HEAD")); err == nil {
		if name, ok := strings.CutPrefix(head, "ref: refs/remotes/origin/"); ok {
			return branch == name
		}
	}
	usual := []string{"main", "master"}
	if slices.Contains(usual, branch) {
		return true
	}
	packed, _ := readUpTo(filepath.Join(git, "packed-refs"), maxConfig) //nolint:errcheck // Without it, no branch is in there.
	return !slices.ContainsFunc(usual, func(name string) bool {
		_, err := os.Stat(filepath.Join(git, "refs", "heads", name))
		return err == nil || strings.Contains(packed+"\n", " refs/heads/"+name+"\n")
	})
}
