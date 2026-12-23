package coding

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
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
	// Joined has the other folders that are this project too.
	Joined []Repository
}

// joined returns, for each project that counts as another one, that other one.
func (db *DB) joined(ctx context.Context) (map[string]Repository, error) {
	rows, err := db.q.ListJoined(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which projects are one: %w", err)
	}
	joined := make(map[string]Repository, len(rows))
	for _, row := range rows {
		joined[row.Project] = repositoryNamed(row.ID, deref(row.Name), deref(row.Path), row.Temporary)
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

// nameProjects puts each of all sessions in the project that it counts for, and says what differs in
// two projects with one name, and in two folders of one project.
func (db *DB) nameProjects(ctx context.Context, sessions []*Session) error {
	joined, err := db.joined(ctx)
	if err != nil {
		return err
	}
	projects, folders := map[string]*Repository{}, map[string]map[string]*Repository{}
	lastUsed := map[string]time.Time{}
	for _, s := range sessions {
		s.own = s.Repository
		if other, ok := joined[s.own.ID]; ok {
			s.Repository = other
		}
		id, at := s.Repository.ID, timeOf(deref(s.row.LastActivityAt))
		if projects[id] == nil {
			project, folder := s.Repository, s.Repository
			projects[id], folders[id] = &project, map[string]*Repository{id: &folder}
		}
		if folders[id][s.own.ID] == nil {
			folder := s.own
			folders[id][s.own.ID] = &folder
		}
		if at.After(lastUsed[id]) {
			lastUsed[id] = at
		}
		if s.own.ID != id && at.After(lastUsed[s.own.ID]) {
			lastUsed[s.own.ID] = at
		}
	}
	tellApart(projects, lastUsed)
	for _, of := range folders {
		tellApart(of, lastUsed)
	}
	for _, s := range sessions {
		if of := folders[s.Repository.ID]; len(of) > 1 {
			s.own = *of[s.own.ID]
			s.Copy = of[s.own.ID]
		}
		// While the name of a project is not known, a session has that of its folder.
		if project := projects[s.Repository.ID]; s.Repository.Name == project.Name && s.Repository.Path == project.Path {
			s.Repository = *project
		}
	}
	return nil
}

// tellApart says what differs in those with one name.
func tellApart(repositories map[string]*Repository, lastUsed map[string]time.Time) {
	byName := map[string][]*Repository{}
	for _, r := range repositories {
		byName[r.Name] = append(byName[r.Name], r)
	}
	for _, alike := range byName {
		if len(alike) == 1 {
			continue
		}
		setParents(alike)
		for _, r := range alike {
			if r.Path == "" {
				r.LastUsed = lastUsed[r.ID]
			}
		}
	}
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

// Projects returns the projects with a session, the last used one first.
func (db *DB) Projects(ctx context.Context) ([]Project, error) {
	sessions, err := db.allSessions(ctx) // The last one first.
	if err != nil {
		return nil, err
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
		if s.own.ID != s.Repository.ID && !seen[s.own.ID] {
			seen[s.own.ID] = true
			p.Joined = append(p.Joined, s.own)
		}
	}
	return projects, nil
}

var (
	// temporaryIn has where systems put temporary folders.
	temporaryIn = regexp.MustCompile(`^(/private)?/(tmp|var/tmp|var/folders|dev/shm|run)/`)
	// temporaryPart is the name of a folder for things that nobody keeps, or one that mktemp makes.
	temporaryPart = regexp.MustCompile(`(?i)/(\.?te?mp|scratch|scratchpad|tmp\.[^/]+)(/|$)`)
	// testFolder is what a test run makes: t.TempDir of Go, with the name of the test, and tmp_path of
	// pytest.
	testFolder = regexp.MustCompile(`/((Test|Benchmark|Fuzz|Example)[^/]*\d/\d{3}|pytest-of-[^/]+/pytest-\d+)(/|$)`)
)

// chatFolders is where a program makes a folder for each chat that has no project: T3 Code. These chats
// are one project, chatsName, because each of these folders is used once, and a list of them says
// nothing.
var chatFolders = regexp.MustCompile(`^.+/\.t3/scratch(/|$)`)

const chatsName = "Chats without a project"

// chatsFolder returns the folder with all chats of the program when a folder is one of them, or "". It
// looks only at the path.
func chatsFolder(folder string) string {
	return strings.TrimSuffix(chatFolders.FindString(folder), "/")
}

// IsChats reports whether a folder has the chats without a project, or is that of one.
func IsChats(folder string) bool { return chatsFolder(folder) != "" }

// isTemporary reports whether a folder is, or is in, one that a program or a person made for a short time.
func isTemporary(folder string) bool {
	if chatsFolder(folder) != "" {
		return false
	}
	return temporaryIn.MatchString(folder) || temporaryPart.MatchString(folder) || testFolder.MatchString(folder)
}

// AnswerSame stores whether two projects are one. When they are, everything of the first one counts
// as of the other one, until Separate, also what the user allows. It fails with ErrNotFound when one of them has no session.
func (db *DB) AnswerSame(ctx context.Context, project, other string, same bool) error {
	projects, err := db.Projects(ctx)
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
	now := time.Now().UnixMicro()
	err = db.write(ctx, func(q *codingsqlite.Queries) error {
		if !same {
			said, err := readSame(ctx, q)
			if err != nil || said.remoteOf(project) == "" || said.remoteOf(project) != said.remoteOf(other) {
				return err // They are two anyway.
			}
			return q.KeepAlone(ctx, codingsqlite.KeepAloneParams{Project: project, AnsweredAt: now})
		}
		// It can have been one with a project that has no session any more.
		if _, err := q.Separate(ctx, project); err != nil {
			return err
		}
		return q.JoinProject(ctx, codingsqlite.JoinProjectParams{Project: project, Other: other, AnsweredAt: now})
	})
	if err != nil {
		return fmt.Errorf("store whether two projects are one: %w", err)
	}
	return db.joinCopies(ctx)
}

// Separate makes a project one of its own again, which stays alone also when other copies
// come later. It fails with ErrNotFound when it is. What the user decided meanwhile stays with the other one, and the summaries of
// its check-ups go, because they can be about both.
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
		// What the user joined with it goes with it, and would bring it back.
		said, err := readSame(ctx, q)
		if err != nil {
			return err
		}
		for _, id := range said.group(project) {
			if err := q.KeepAlone(ctx, codingsqlite.KeepAloneParams{Project: id, AnsweredAt: time.Now().UnixMicro()}); err != nil {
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
	return db.joinCopies(ctx)
}
