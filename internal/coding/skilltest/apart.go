package skilltest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// closedForAgents are folders below which Claude Code writes nothing, whatever its rules allow: the "protected paths"
// of https://code.claude.com/docs/en/permission-modes, checked with 2.1.358.
var closedForAgents = []string{".git", ".config/git", ".claude", ".vscode", ".idea", ".husky", ".cargo", ".devcontainer", ".yarn", ".mvn"}

// IsClosedForAgents reports whether Claude Code could write nothing in a folder. The path must have no links.
func IsClosedForAgents(path string) bool {
	path = strings.ToLower(filepath.ToSlash(path)) + "/" // Most Macs don't tell .Claude from .claude.
	return slices.ContainsFunc(closedForAgents, func(name string) bool { return strings.Contains(path, "/"+name+"/") })
}

// IsWithin reports whether a path is the folder or in it, also by another spelling or through a link. The path need not exist.
func IsWithin(folder, path string) bool {
	_, isIt := NameIn(folder, path)
	return isIt
}

// NameIn is the name of a path in a folder, with slashes and as the path has it. It is "." for the folder itself.
func NameIn(folder, path string) (name string, isIn bool) {
	top, err := os.Stat(folder)
	if err != nil {
		return "", false
	}
	for at := realPlace(path); ; at = filepath.Dir(at) {
		if info, err := os.Stat(at); err == nil && os.SameFile(top, info) {
			return filepath.ToSlash(filepath.Join(".", name)), true
		}
		if at == filepath.Dir(at) {
			return "", false
		}
		name = filepath.Join(filepath.Base(at), name)
	}
}

// realPlace is a path without links, as far as it exists.
func realPlace(path string) string {
	place, err := filepath.EvalSymlinks(path)
	if err == nil {
		return place
	}
	if parent := filepath.Dir(path); errors.Is(err, fs.ErrNotExist) && parent != path {
		return filepath.Join(realPlace(parent), filepath.Base(path))
	}
	return path
}

// Apart is nil when nothing of a folder can come into a copy that CopyOld makes of the project, or into its Supplies. A
// folder in the project must be one that Git ignores and of which no commit has or had a file. Else the error says why.
func Apart(ctx context.Context, project, folder string) error {
	if IsWithin(folder, project) && !IsWithin(project, folder) {
		return nil // The project is in it.
	}
	name, isInside := NameIn(project, folder)
	for _, place := range instructions {
		if place = filepath.Join(project, filepath.FromSlash(place)); name == "." || IsWithin(place, folder) || IsWithin(folder, place) {
			return errors.New("it is in or above a folder with instructions or skills, which the copies get")
		}
	}
	if !isInside {
		return nil
	}
	if slices.ContainsFunc(strings.Split(name, "/"), func(part string) bool {
		return slices.ContainsFunc(packageFolders, func(packages string) bool { return strings.EqualFold(part, packages) })
	}) {
		return errors.New("it is in a folder with packages, which the copies get")
	}
	files := ":(literal,icase)" + name
	for _, args := range [][]string{
		{"ls-files", "--cached", "--", files},
		// Without the whole history Git leaves out a side branch that added a file and took it out again.
		{"rev-list", "-1", "--full-history", "--all", "HEAD", "--", files},
	} {
		found, err := git(ctx, project, args...)
		if err != nil {
			return fmt.Errorf("Git can't say if a commit has a file of it: %w", err) //nolint:staticcheck // ST1005: a name.
		}
		if len(found) > 0 {
			return errors.New("Git has a file of it, or had one in an earlier commit") //nolint:staticcheck // As above.
		}
	}
	_, err := git(ctx, project, "check-ignore", "-q", "--", "./"+name)
	if err == nil {
		var shown []byte
		if shown, err = git(ctx, project, "ls-files", "--others", "--exclude-standard", "--", files); err == nil && len(shown) == 0 {
			return nil
		}
	}
	return fmt.Errorf("Git does not ignore it. The line /%s/ in the file .gitignore changes that", name) //nolint:staticcheck // As above.
}
