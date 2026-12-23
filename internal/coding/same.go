package coding

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
)

// ErrSameProject reports that a project cannot be joined with itself.
var ErrSameProject = errors.New("coding: these are one project already")

// Project is a project with what it takes to tell it from another one.
type Project struct {
	Repository Repository
	Sessions   int
	// FirstActivity and LastActivity are those of its sessions.
	FirstActivity, LastActivity time.Time
	// Joined has the folders that the user said are this project too.
	Joined []Repository
}

// Because says why two projects look like one.
type Because string

const (
	// SameAddress is for two copies of one repository of a server.
	SameAddress Because = "same_address"
	// Moved is for two folders with one name, where the first is gone, was last used before the second
	// one was, and has a session that goes on in the second. Many folders have a name such as work or
	// 001, so the name alone says nothing.
	Moved Because = "moved"
)

// Alike is a question to the user: is Project the same as Into, which was used last?
type Alike struct {
	Project, Into string
	Because       Because
}

// joined returns, for each project that the user said is another one, that other one.
func (db *DB) joined(ctx context.Context) (map[string]Repository, error) {
	rows, err := db.q.ListJoined(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which projects are one: %w", err)
	}
	joined := make(map[string]Repository, len(rows))
	for _, row := range rows {
		joined[row.Project] = repositoryNamed(row.ID, deref(row.Name), deref(row.Path))
	}
	return joined, nil
}

// group returns the ids of all projects that are one with this one, which is in it.
func (db *DB) group(ctx context.Context, id string) ([]string, error) {
	joined, err := db.joined(ctx)
	if err != nil {
		return nil, err
	}
	if other, ok := joined[id]; ok {
		id = other.ID
	}
	ids := []string{id}
	for project, other := range joined {
		if other.ID == id {
			ids = append(ids, project)
		}
	}
	return ids, nil
}

// nameProjects puts each of all sessions in the project that the user said it is of, and says what
// differs in two projects with one name.
func (db *DB) nameProjects(ctx context.Context, sessions []*Session) error {
	joined, err := db.joined(ctx)
	if err != nil {
		return err
	}
	byID, byName := map[string]*Repository{}, map[string][]*Repository{}
	lastUsed := map[string]time.Time{}
	for _, s := range sessions {
		s.own = s.Repository
		if other, ok := joined[s.own.ID]; ok {
			s.Repository = other
		}
		id, at := s.Repository.ID, timeOf(deref(s.row.LastActivityAt))
		if byID[id] == nil {
			project := s.Repository
			byID[id], byName[project.Name] = &project, append(byName[project.Name], &project)
		}
		if at.After(lastUsed[id]) {
			lastUsed[id] = at
		}
	}
	for _, projects := range byName {
		if len(projects) == 1 {
			continue
		}
		setParents(projects)
		for _, project := range projects {
			if project.Path == "" {
				project.LastUsed = lastUsed[project.ID]
			}
		}
	}
	for _, s := range sessions {
		// While the name of a project is not known, a session has that of its folder.
		if project := byID[s.Repository.ID]; s.Repository.Name == project.Name && s.Repository.Path == project.Path {
			s.Repository = *project
		}
	}
	return nil
}

// setParents gives each project with a path the end of what is above its folder, as long as it takes
// to differ from the others.
func setParents(projects []*Repository) {
	for length := 1; ; length++ {
		seen, isLast, differ := map[string]bool{}, true, true
		for _, project := range projects {
			if project.Path == "" {
				continue
			}
			above := path.Dir(project.Path)
			folders := strings.Split(strings.Trim(above, "/"), "/")
			if project.Parent = above; length < len(folders) {
				project.Parent, isLast = strings.Join(folders[len(folders)-length:], "/"), false
			}
			differ = differ && !seen[project.Parent]
			seen[project.Parent] = true
		}
		if differ || isLast {
			return
		}
	}
}

// Projects returns the projects with a session, the last used one first, and which of them look like
// one.
func (db *DB) Projects(ctx context.Context) ([]Project, []Alike, error) {
	sessions, err := db.allSessions(ctx) // The last one first.
	if err != nil {
		return nil, nil, err
	}
	var projects []Project
	place := map[string]int{}
	seen := map[string]bool{}
	for i := range sessions {
		s := &sessions[i]
		if s.Repository.ID == "" {
			continue
		}
		at, ok := place[s.Repository.ID]
		if !ok {
			at = len(projects)
			place[s.Repository.ID] = at
			projects = append(projects, Project{Repository: s.Repository, FirstActivity: s.LastActivity, LastActivity: s.LastActivity})
		}
		p := &projects[at]
		p.Sessions++
		if !s.StartedAt.IsZero() && s.StartedAt.Before(p.FirstActivity) {
			p.FirstActivity = s.StartedAt
		}
		if s.own.ID != s.Repository.ID {
			if !seen[s.own.ID] {
				folder := s.own
				if folder.Path == "" {
					folder.LastUsed = s.LastActivity
				}
				seen[folder.ID] = true
				p.Joined = append(p.Joined, folder)
			}
		}
	}
	for i := range projects {
		projects[i].nameFolders()
	}
	alike, err := db.alike(ctx, projects)
	return projects, alike, err
}

// nameFolders says what differs in the folders of a project that have one name.
func (p *Project) nameFolders() {
	own := p.Repository // What it is called in a list of projects stays.
	byName := map[string][]*Repository{own.Name: {&own}}
	for i := range p.Joined {
		folder := &p.Joined[i]
		byName[folder.Name] = append(byName[folder.Name], folder)
	}
	for _, folders := range byName {
		if len(folders) > 1 {
			setParents(folders)
			continue
		}
		folders[0].LastUsed = time.Time{}
	}
}

func (db *DB) alike(ctx context.Context, projects []Project) ([]Alike, error) {
	remotes, err := db.q.ListRemotes(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the addresses of the repositories: %w", err)
	}
	rows, err := db.q.ListApart(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which projects are two: %w", err)
	}
	remote := make(map[string]string, len(remotes))
	for _, row := range remotes {
		remote[row.ID] = row.Remote
	}
	apart := make(map[codingsqlite.ListApartRow]bool, len(rows))
	for _, row := range rows {
		apart[row], apart[codingsqlite.ListApartRow{Project: row.Other, Other: row.Project}] = true, true
	}
	continued, err := db.q.ListContinuedProjects(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which projects go on from another one: %w", err)
	}
	var copies, moved []Alike
	for i := range projects {
		// One question for each project, and the one with the best reason.
		older, into := &projects[i], map[Because]string{}
		for j := range projects[:i] {
			newer := &projects[j]
			because := db.looksLike(older, newer, remote, continued)
			if because != "" && into[because] == "" && !areApart(older, newer, apart) {
				into[because] = newer.Repository.ID
			}
		}
		if id := into[SameAddress]; id != "" {
			copies = append(copies, Alike{Project: older.Repository.ID, Into: id, Because: SameAddress})
		} else if id := into[Moved]; id != "" {
			moved = append(moved, Alike{Project: older.Repository.ID, Into: id, Because: Moved})
		}
	}
	return append(copies, moved...), nil
}

func (db *DB) looksLike(older, newer *Project, remote map[string]string, continued []codingsqlite.ListContinuedProjectsRow) Because {
	one, other := remotesOf(older, remote), remotesOf(newer, remote)
	switch {
	case slices.ContainsFunc(one, func(id string) bool { return slices.Contains(other, id) }):
		return SameAddress
	case len(one) > 0 && len(other) > 0, older.Repository.Name != newer.Repository.Name, newer.FirstActivity.Before(older.LastActivity),
		isTemporary(older.Repository.Path), isTemporary(newer.Repository.Path):
		return ""
	case !slices.ContainsFunc(continued, func(row codingsqlite.ListContinuedProjectsRow) bool {
		return row.Older == older.Repository.ID && newer.has(row.Newer) // A joined folder can be there still.
	}):
		return ""
	case older.Repository.Path != "" && db.folders.isGone(older.Repository.Path):
		return Moved
	}
	return "" // Nobody knows whether a folder is gone whose path is too old to be stored.
}

// areApart reports whether the user said that a folder of one project is not one of the other.
func areApart(one, two *Project, apart map[codingsqlite.ListApartRow]bool) bool {
	for _, a := range append([]Repository{one.Repository}, one.Joined...) {
		for _, b := range append([]Repository{two.Repository}, two.Joined...) {
			if apart[codingsqlite.ListApartRow{Project: a.ID, Other: b.ID}] {
				return true
			}
		}
	}
	return false
}

// has reports whether a folder is this project or joined with it.
func (p *Project) has(id string) bool {
	return p.Repository.ID == id || slices.ContainsFunc(p.Joined, func(r Repository) bool { return r.ID == id })
}

// isTemporary reports whether a path is in a folder that a program or a person made for a short time.
func isTemporary(folder string) bool {
	within := strings.TrimPrefix(folder, "/private")
	if slices.ContainsFunc([]string{"/var/folders/", "/dev/shm/", "/run/"}, func(start string) bool { return strings.HasPrefix(within, start) }) {
		return true
	}
	return slices.ContainsFunc(strings.Split(strings.ToLower(folder), "/"), func(part string) bool {
		return strings.HasPrefix(part, "tmp.") || slices.Contains([]string{"tmp", ".tmp", "temp", "scratch", "scratchpad"}, part)
	})
}

func remotesOf(p *Project, remote map[string]string) (ids []string) {
	for _, r := range append([]Repository{p.Repository}, p.Joined...) {
		if id := remote[r.ID]; id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// AnswerSame stores whether two projects are one. When they are, everything of the first one counts
// as of the other one, until Separate. It fails with ErrNotFound when one of them has no session.
func (db *DB) AnswerSame(ctx context.Context, project, other string, same bool) error {
	projects, _, err := db.Projects(ctx)
	if err != nil {
		return err
	}
	for _, id := range []string{project, other} {
		if !slices.ContainsFunc(projects, func(p Project) bool { return p.Repository.ID == id }) {
			return ErrNotFound
		}
	}
	if project == other {
		return ErrSameProject
	}
	err = db.write(ctx, func(q *codingsqlite.Queries) error {
		if err := q.ForgetAnswer(ctx, codingsqlite.ForgetAnswerParams{One: project, Two: other}); err != nil {
			return err
		}
		if same { // It can have been one with a project that has no session any more.
			if _, err := q.Separate(ctx, project); err != nil {
				return err
			}
		}
		return q.AnswerSame(ctx, codingsqlite.AnswerSameParams{Project: project, Other: other, Same: flag(same), AnsweredAt: time.Now().UnixMicro()})
	})
	if err != nil {
		return fmt.Errorf("store whether two projects are one: %w", err)
	}
	return nil
}

// Separate makes a project one of its own again. It fails with ErrNotFound when it is. What the user
// decided meanwhile stays with the other one, and the summaries of its check-ups go, because they can
// be about both.
func (db *DB) Separate(ctx context.Context, project string) error {
	ids, err := db.group(ctx, project)
	if err != nil {
		return err
	}
	separated := int64(0)
	err = db.write(ctx, func(q *codingsqlite.Queries) (err error) {
		if separated, err = q.Separate(ctx, project); err != nil || separated == 0 {
			return err
		}
		for _, id := range ids {
			if err := q.ClearSummaries(ctx, id); err != nil {
				return err
			}
		}
		return q.NoteRemoval(ctx)
	})
	if err != nil {
		return fmt.Errorf("separate two projects: %w", err)
	}
	if separated == 0 {
		return ErrNotFound
	}
	return nil
}
