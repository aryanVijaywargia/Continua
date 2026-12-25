package coding

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
	"github.com/continua-ai/continua/internal/coding/shell"
)

// worktreeHome is where a program puts the worktrees of all repositories, each in two folders. The
// first one has the name of the repository, or with Codex the second one.
var worktreeHome = regexp.MustCompile(`^((.*)/(\.[^/]+/worktrees|\.claude-worktrees)/([^/]+))/([^/]+)`)

func repositoryIn(home []string) string {
	if strings.HasPrefix(home[3], ".codex/") {
		return home[5]
	}
	return home[4]
}

// worktreesOf returns the folders of the worktrees that a repository has a note about. The note stays
// when somebody deletes the folder without Git.
func worktreesOf(project string) []string { return worktreesIn(filepath.Join(project, ".git")) }

// worktreesIn is worktreesOf for the folder of the repository itself.
func worktreesIn(git string) (worktrees []string) {
	notes, err := os.ReadDir(filepath.Join(git, "worktrees"))
	if err != nil {
		return nil
	}
	for _, note := range notes {
		if folder := worktreeIn(filepath.Join(git, "worktrees", note.Name())); folder != "" {
			worktrees = append(worktrees, folder)
		}
	}
	return worktrees
}

// mainsOfDeleted returns the project of each deleted worktree that counts as a project of its own,
// because nobody looked at it while it was there. A note in the repository proves where it came from.
// The command that made it, the folder that it is in, another worktree beside it, and the name of the
// repository in its path only say it, so they have to agree, and give an agent no more than it had.
// The answer stays for good, so in doubt there is none.
func (db *DB) mainsOfDeleted(ctx context.Context, rows []codingsqlite.Repository) (map[string]string, error) {
	w := worktrees{db: db, projects: map[string]*codingsqlite.Repository{}, notes: map[string]naming{}, commands: map[string]naming{}, unknown: map[string]bool{}}
	var deleted []*codingsqlite.Repository
	for i := range rows {
		row := &rows[i]
		folder := deref(row.Path)
		if repositoryID(folder) != row.ID { // It has a hidden secret in it.
			w.unknown[path.Base(folder)] = true
			continue
		}
		w.rows, w.projects[row.ID] = append(w.rows, row), row
		if deref(row.Project) == row.ID && db.folders.isGone(folder) {
			deleted = append(deleted, row)
		}
	}
	if len(deleted) == 0 {
		return nil, nil
	}
	if err := w.read(ctx); err != nil {
		return nil, err
	}
	lost, err := db.q.ListProjectsWithoutPath(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the projects without a path: %w", err)
	}
	for _, project := range lost {
		if w.projects[project.ID] == nil { // Its path can be in a history file.
			w.unknown[deref(project.Name)] = true
		}
	}
	joins, err := readSame(ctx, db.q)
	if err != nil {
		return nil, err
	}
	w.alone = joins.alone
	mayTell, err := readMayTell(ctx, db.q)
	if err != nil {
		return nil, err
	}
	found := map[string]string{}
	for _, row := range deleted {
		if joins.alone[row.ID] || len(joins.group(row.ID)) > 1 {
			continue // The user said what it is.
		}
		main, ok := w.notes.of(w.worktreeOf(*row.Path, w.notes))
		if !ok {
			var says naming
			says.add(w.commands[w.worktreeOf(*row.Path, w.commands)])
			says.add(w.around(row))
			says.add(w.beside(row))
			says.add(w.named(row))
			if main = says.main; main != nil && mayTell(main.ID) != mayTell(row.ID) {
				continue
			}
		}
		if main != nil && main != row && !haveTwoAddresses(main, row) {
			found[row.ID] = *main.Path
		}
	}
	return found, nil
}

func haveTwoAddresses(a, b *codingsqlite.Repository) bool {
	return hasAddress(a) && hasAddress(b) && *a.Remote != *b.Remote
}

func hasAddress(row *codingsqlite.Repository) bool {
	return row.Remote != nil && *row.Remote != hiddenAddress
}

// naming is the project that something names. It is none when two are named.
type naming struct {
	main *codingsqlite.Repository
	two  bool
}

func (s *naming) add(other naming) {
	s.two = s.two || other.two || s.main != nil && other.main != nil && s.main != other.main
	if s.main == nil {
		s.main = other.main
	}
	if s.two {
		s.main = nil
	}
}

// namings has what is said of a folder.
type namings map[string]naming

func (s namings) add(folder string, main *codingsqlite.Repository) {
	if main != nil {
		says := s[folder]
		says.add(naming{main: main})
		s[folder] = says
	}
}

// of returns the project that is named, and false when nothing is said.
func (s namings) of(folder string) (*codingsqlite.Repository, bool) {
	says, ok := s[folder]
	return says.main, ok
}

type worktrees struct {
	db *DB
	// rows and projects have the folders whose path is known.
	rows            []*codingsqlite.Repository
	projects        map[string]*codingsqlite.Repository
	alone           map[string]bool
	notes, commands namings
	// unknown has the names of the folders whose path is not known.
	unknown map[string]bool
}

// worktreeOf returns the deleted worktree that a folder is in and that is named, or "". What was in a
// worktree that is still there can have been something else.
func (w *worktrees) worktreeOf(folder string, named namings) string {
	for at := folder; at != path.Dir(at); at = path.Dir(at) {
		if _, ok := named[at]; ok {
			if w.db.folders.isGone(at) {
				return at
			}
			return ""
		}
	}
	return ""
}

func (w *worktrees) read(ctx context.Context) error {
	for _, row := range w.rows {
		if deref(row.Project) == row.ID {
			for _, worktree := range w.db.folders.worktreesOf(*row.Path) {
				w.notes.add(worktree, row)
			}
		}
	}
	commands, err := w.db.q.ListWorktreeCommands(ctx)
	if err != nil {
		return fmt.Errorf("read the commands that made worktrees: %w", err)
	}
	for _, command := range commands {
		if worktree, main := madeBy(command); worktree != "" {
			w.commands.add(worktree, w.projectOf(main))
		}
	}
	return nil
}

// projectOf returns the project that a folder counts for, or nil when its path is not known.
func (w *worktrees) projectOf(folder string) *codingsqlite.Repository {
	folder = repositoryFolder(folder)
	if row := w.projects[repositoryID(folder)]; row != nil {
		return w.projects[deref(row.Project)]
	}
	if project, there := w.db.folders.projectOf(folder); there && project != "" {
		return w.projects[repositoryID(project)]
	}
	return nil
}

// oneWorktree is a line that only makes a worktree, so that its result is the one of Git.
var oneWorktree = regexp.MustCompile(`^\s*(cd [^|;&()<>$\x60\n]+&& )?git [^|;&()<>$\x60\n]*worktree add [^|;&()<>$\x60\n]*$`)

// madeBy returns the worktree that a line made, and the folder that Git worked in. The line has to say
// that folder, because the shell of an agent can be in another one than its session.
func madeBy(text string) (worktree, from string) {
	if !oneWorktree.MatchString(text) {
		return "", ""
	}
	commands := shell.Parse(text).Commands
	for i := range commands {
		c := &commands[i]
		args := c.Args
		switch {
		case c.Program == "cd" && len(args) == 1:
			from = args[0]
			continue
		case c.Program != "git":
			return "", ""
		case len(args) > 2 && args[0] == "-C":
			from, args = within(from, args[1]), args[2:]
		}
		if len(args) < 3 || args[0] != "worktree" || args[1] != "add" {
			return "", ""
		}
		worktree = pathOf(args[2:])
	}
	if !filepath.IsAbs(from) || worktree == "" {
		return "", ""
	}
	return within(from, worktree), filepath.Clean(from)
}

// pathOf returns the path in the arguments of `git worktree add`.
func pathOf(args []string) string {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-b", args[i] == "-B", args[i] == "--reason":
			i++
		case !strings.HasPrefix(args[i], "-"):
			return args[i]
		}
	}
	return ""
}

// around returns the project that has the folder for its worktrees in it.
func (w *worktrees) around(row *codingsqlite.Repository) naming {
	home := worktreeHome.FindStringSubmatch(*row.Path)
	if len(home) == 0 || isHome(home[2]) {
		return naming{}
	}
	if main := w.projectOf(home[2]); main != nil && w.isRepository(main) {
		return naming{main: main}
	}
	return naming{}
}

// beside returns the project of the other worktrees in the folder that one is in.
func (w *worktrees) beside(row *codingsqlite.Repository) (says naming) {
	home := worktreeHome.FindStringSubmatch(*row.Path)
	if len(home) == 0 || repositoryIn(home) != home[4] { // Codex has a folder for each worktree.
		return naming{}
	}
	for _, other := range w.rows {
		if other.Project != nil && *other.Project != other.ID && strings.HasPrefix(*other.Path, home[1]+"/") {
			says.add(naming{main: w.projects[*other.Project]})
		}
	}
	return says
}

// named returns the only repository with the name that is in the path of a worktree.
func (w *worktrees) named(row *codingsqlite.Repository) (says naming) {
	home := worktreeHome.FindStringSubmatch(*row.Path)
	if home == nil {
		return naming{}
	}
	if w.unknown[repositoryIn(home)] {
		return naming{two: true}
	}
	for _, other := range w.rows {
		if deref(other.Project) != other.ID || path.Base(*other.Path) != repositoryIn(home) || worktreeHome.MatchString(*other.Path) ||
			isTemporary(*other.Path) && !isTemporary(*row.Path) {
			continue
		}
		isRepository := w.isRepository(other)
		if _, there := w.db.folders.projectOf(*other.Path); there && !isRepository {
			continue // It has no worktrees.
		}
		switch {
		case !isRepository || w.alone[other.ID]:
			return naming{two: true} // It can be of this one too.
		case says.main == nil || !hasAddress(says.main) || !hasAddress(other) || haveTwoAddresses(says.main, other):
			says.add(naming{main: other}) // Two copies are one project.
		}
	}
	return says
}

func (w *worktrees) isRepository(project *codingsqlite.Repository) bool {
	return hasAddress(project) || w.db.folders.isRepository(*project.Path)
}
