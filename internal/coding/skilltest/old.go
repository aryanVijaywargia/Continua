package skilltest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ErrNoCommit is for a time from which the project has no commit.
var ErrNoCommit = errors.New("the project has no commit from before that time")

// instructions are the files with which the person tells the agent what to do. An old copy has those of today.
var instructions = append([]string{"CLAUDE.md", "AGENTS.md", ".agents/skills", ".claude/settings.json"}, setup...)

// CommitBefore is the last commit of the project before a time: on this branch when it is still there, or else on the
// one that is checked out.
func CommitBefore(ctx context.Context, project, branch string, at time.Time) (string, error) {
	from := "HEAD"
	if branch != "" && !strings.HasPrefix(branch, "-") {
		if _, err := git(ctx, project, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch+"^{commit}"); err == nil {
			from = "refs/heads/" + branch
		}
	}
	commit, err := git(ctx, project, "rev-list", "-1", "--before="+strconv.FormatInt(at.Unix(), 10), from)
	if err != nil {
		return "", fmt.Errorf("look for the commit: %w", err)
	}
	if strings.TrimSpace(string(commit)) == "" {
		return "", ErrNoCommit
	}
	return strings.TrimSpace(string(commit)), nil
}

// CopyOld is Copy of the project as it was at a commit, with the instructions, skills and settings that the agent gets in it now.
// It changes nothing in the project. The folder must not exist.
func CopyOld(ctx context.Context, project, commitID, folder string) (copied *Copied, err error) {
	old := folder + ".old"
	index := old + ".index"
	defer func() { err = errors.Join(err, takeAway(old), os.RemoveAll(index)) }()
	if err := os.MkdirAll(filepath.Dir(folder), 0o700); err != nil {
		return nil, fmt.Errorf("make the folder of the copies: %w", err)
	}
	if err := os.Mkdir(old, 0o700); err != nil {
		return nil, fmt.Errorf("make the folder of the copy: %w", err)
	}
	for _, args := range [][]string{{"read-tree", commitID}, {"checkout-index", "--all", "--prefix=" + old + "/"}} {
		// A file that Git LFS has elsewhere stays the note that Git has of it.
		cmd := gitCommand(ctx, project, append([]string{"-c", "filter.lfs.smudge=", "-c", "filter.lfs.process=", "-c", "filter.lfs.required=false"}, args...)...)
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index)
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("take the project from Git: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	if err := todaysInstructions(project, old); err != nil {
		return nil, err
	}
	if err := commit(ctx, old); err != nil {
		return nil, err
	}
	return Copy(ctx, old, folder, "")
}

// TakeAway deletes a folder of copies, also what the packages in it closed for writing.
func TakeAway(folder string) error { return takeAway(folder) }

// todaysInstructions puts the files of the setup as they are now in the place of the old ones.
func todaysInstructions(project, old string) error {
	names := []string{}
	copied, err := os.OpenRoot(old) // Nothing that is deleted through it can be outside of the copy.
	if err != nil {
		return fmt.Errorf("take out the old instructions: %w", err)
	}
	defer func() { _ = copied.Close() }()
	for _, place := range instructions {
		folder := filepath.Dir(filepath.FromSlash(place))
		if folder == "." {
			continue
		}
		// What stands behind a link is not the copy's, or it has a name of its own.
		wasLink, isLink := isLink(filepath.Join(old, folder)), isLink(filepath.Join(project, folder))
		if wasLink || isLink {
			if err := copied.RemoveAll(folder); err != nil {
				return fmt.Errorf("take out the old instructions: %w", err)
			}
		}
		if isLink {
			names = append(names, filepath.ToSlash(folder))
		}
	}
	for _, place := range instructions {
		if err := copied.RemoveAll(filepath.FromSlash(place)); err != nil {
			return fmt.Errorf("take out the old instructions: %w", err)
		}
		more, err := filesIn(project, place)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		names = append(names, more...)
	}
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		if _, _, err := copyFile(project, old, name, ""); err != nil {
			return fmt.Errorf("copy %s: %w", name, err)
		}
	}
	return nil
}

func isLink(name string) bool {
	info, err := os.Lstat(name)
	return err == nil && info.Mode()&fs.ModeSymlink != 0
}

// Commit adds all that is in a copy to its repository, also a file that Git would ignore, so that a copy of it has that too.
func Commit(ctx context.Context, folder string) error { return commit(ctx, folder) }

// IsRoot reports whether a folder is the top folder of a repository, and not one inside of it.
func IsRoot(ctx context.Context, project string) bool {
	inside, err := git(ctx, project, "rev-parse", "--show-prefix")
	return err == nil && strings.TrimSpace(string(inside)) == ""
}
