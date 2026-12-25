package coding

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/sync/singleflight"
)

// Checkout is the working copy in the folder of a project, for a file that somebody changes there.
type Checkout struct {
	// Branch is the open one, or "" when none is, such as after the checkout of a tag.
	Branch string
	// Worktrees is true when the repository has other working copies, which don't get the change before it is
	// committed and merged.
	Worktrees bool
}

var (
	// checkouts has the looks that go on. A disk that does not answer has one, and not one for each page.
	checkouts singleflight.Group
	// usualMain is a branch with a usual name for the main one, here or on a server.
	usualMain = regexp.MustCompile(`(?m) refs/(?:heads|remotes/[^/\s]+)/(?:main|master)$`)
)

// CheckoutOf returns the working copy with this file of a project when a change there does not reach everybody at
// once: the open branch is not the main one, or there are other worktrees. Without that, when the files of Git do not
// say it, or when the time is over, it returns nil. It starts no program.
func CheckoutOf(ctx context.Context, project, file string) *Checkout {
	look := checkouts.DoChan(project+"\x00"+file, func() (any, error) { return checkoutOf(project, file), nil })
	select {
	case <-ctx.Done():
		return nil
	case found := <-look:
		checkout, _ := found.Val.(*Checkout) //nolint:errcheck // It is always one.
		return checkout
	}
}

func checkoutOf(project, file string) *Checkout {
	main, git, there := projectAndGit(project)
	if !there || git == "" || !hasOwnGit(project, file) {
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
	c := &Checkout{Branch: branch, Worktrees: slices.ContainsFunc(worktreesIn(git), func(folder string) bool {
		_, err := os.Lstat(filepath.Join(folder, ".git")) // Without it, only some files are left of a deleted one.
		return err == nil && !sameFolder(folder, main)
	})}
	if !c.Worktrees && isMainBranch(git, branch) {
		return nil
	}
	return c
}

// hasOwnGit reports whether the repository of the project folder is the one that the file is in, with a HEAD that is
// about this folder. That is not so for a linked worktree, and for a file in a submodule.
func hasOwnGit(project, file string) bool {
	inside, err := filepath.Rel(project, filepath.Dir(file))
	if err != nil || !filepath.IsLocal(inside) {
		return false
	}
	for ; inside != "."; inside = filepath.Dir(inside) {
		if _, err := os.Lstat(filepath.Join(project, inside, ".git")); err == nil {
			return false
		}
	}
	link, err := readShort(filepath.Join(project, ".git"))
	if err != nil {
		info, err := os.Stat(filepath.Join(project, ".git"))
		return err == nil && info.IsDir()
	}
	part, ok := strings.CutPrefix(link, "gitdir:")
	if !ok {
		return false
	}
	_, err = os.Lstat(filepath.Join(within(project, strings.TrimSpace(part)), "commondir"))
	return os.IsNotExist(err)
}

// isMainBranch goes by what the servers call their main branch, and else by the usual names.
func isMainBranch(git, branch string) bool {
	if branch == "" {
		return false
	}
	places := []string{filepath.Join(git, "refs", "heads")}
	remotes, _ := os.ReadDir(filepath.Join(git, "refs", "remotes")) //nolint:errcheck // Without it, there is no server.
	var mains []string
	for _, remote := range remotes {
		place := filepath.Join(git, "refs", "remotes", remote.Name())
		places = append(places, place)
		if head, err := readShort(filepath.Join(place, "HEAD")); err == nil {
			if name, ok := strings.CutPrefix(head, "ref: refs/remotes/"+remote.Name()+"/"); ok {
				mains = append(mains, name)
			}
		}
	}
	if len(mains) > 0 {
		return slices.Contains(mains, branch)
	}
	if branch == "main" || branch == "master" {
		return true
	}
	packed, _ := readUpTo(filepath.Join(git, "packed-refs"), maxConfig) //nolint:errcheck // Without it, no branch is in there.
	return !usualMain.MatchString(packed) && !slices.ContainsFunc(places, func(place string) bool {
		_, err := os.Stat(filepath.Join(place, "main"))
		_, otherErr := os.Stat(filepath.Join(place, "master"))
		return err == nil || otherErr == nil
	})
}
