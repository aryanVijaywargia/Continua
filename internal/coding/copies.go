package coding

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/continua-ai/continua/db/gen/go/codingsqlite"
)

// hiddenAddress stands for the address of a repository after the user hid all text. It is equal to no
// other one, and what was joined before stays joined.
const hiddenAddress = "hidden"

// joinCopies makes one project of all folders with the same address on a server. It undoes that for
// two whose addresses are not the same any more, and for two of which the user lets Continua read only
// one: a permission never grows because folders were joined. A folder that the user separated stays
// alone. When it fails, the next import tries it again.
func (db *DB) joinCopies(ctx context.Context) error {
	db.toJoin.Store(false)
	err := db.joinCopiesNow(ctx)
	if err != nil {
		db.toJoin.Store(true)
	}
	return err
}

func (db *DB) joinCopiesNow(ctx context.Context) error {
	gone, err := db.goneCopies(ctx)
	if err != nil {
		return err
	}
	change, err := planJoins(ctx, db.q, gone)
	if err != nil || change.none() {
		return err
	}
	return db.write(ctx, func(q *codingsqlite.Queries) error {
		change, err := planJoins(ctx, q, gone)
		if err != nil || change.none() {
			return err
		}
		for _, project := range slices.Sorted(maps.Keys(change.undo)) {
			if _, err := q.Separate(ctx, project); err != nil {
				return fmt.Errorf("undo a join: %w", err)
			}
			// A summary can be about both.
			for _, id := range []string{project, change.undo[project]} {
				if err := q.ClearSummaries(ctx, id); err != nil {
					return fmt.Errorf("clear the summaries: %w", err)
				}
			}
		}
		for _, project := range slices.Sorted(maps.Keys(change.join)) {
			// The user can have joined it with a project that is gone or a part of it now.
			if _, err := q.Separate(ctx, project); err != nil {
				return fmt.Errorf("forget an old join: %w", err)
			}
			if err := q.AnswerSame(ctx, codingsqlite.AnswerSameParams{
				Project: project, Other: change.join[project], Same: 1, AnsweredAt: time.Now().UnixMicro(), Automatic: 1,
			}); err != nil {
				return fmt.Errorf("join two copies: %w", err)
			}
		}
		if len(change.undo) == 0 {
			return nil
		}
		return q.NoteRemoval(ctx)
	})
}

// goneCopies returns the projects whose folder is gone, of those that share an address with another
// one. The file system can take its time, so this is no part of a write.
func (db *DB) goneCopies(ctx context.Context) (map[string]bool, error) {
	projects, err := db.q.ListProjectsWithUse(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the projects: %w", err)
	}
	copiesOf := map[string]int{}
	for i := range projects {
		copiesOf[deref(projects[i].Remote)]++
	}
	gone := map[string]bool{}
	for i := range projects {
		if p := &projects[i]; p.Remote != nil && p.Path != nil && copiesOf[*p.Remote] > 1 {
			gone[p.ID] = db.folders.isGone(*p.Path)
		}
	}
	return gone, nil
}

// joinChange says which automatic joins go and which come, each from a project to another one.
type joinChange struct {
	undo, join map[string]string
}

func (c *joinChange) none() bool { return len(c.undo) == 0 && len(c.join) == 0 }

// copies are the folders that count as one project before the automatic joins: one, or some that the
// user joined.
type copies struct {
	// root is the one that the others count as.
	root string
	// allowed is set when agents may get something from each folder.
	allowed bool
	// These say which copies give a joined project its name: some that are not temporary, that are
	// there, that gave it before, and that were used last.
	temporary, gone, before bool
	lastUsed                int64
}

func planJoins(ctx context.Context, q *codingsqlite.Queries, gone map[string]bool) (*joinChange, error) {
	said, err := readSame(ctx, q)
	if err != nil {
		return nil, err
	}
	mayTell, err := readMayTell(ctx, q)
	if err != nil {
		return nil, err
	}
	byID := map[string]*copies{}
	for i := range said.projects {
		p := &said.projects[i]
		root := said.rootOf(p.ID)
		c := byID[root]
		if c == nil {
			c = &copies{root: root, allowed: true}
			byID[root] = c
		}
		c.allowed, c.lastUsed = c.allowed && mayTell(p.ID), max(c.lastUsed, p.LastUsed)
		if p.ID == root {
			c.temporary, c.gone = deref(p.Temporary) == 1, gone[p.ID]
		}
	}
	for _, other := range said.automatic {
		if c := byID[said.rootOf(said.at(other))]; c != nil {
			c.before = true
		}
	}

	// All with one address are one group, and so are two groups when the user joined a folder of each.
	groups := map[*copies]*copies{} // To another one of the group, up to one that is in no other.
	first := func(c *copies) *copies {
		for groups[c] != nil {
			c = groups[c]
		}
		return c
	}
	unite := func(a, b *copies) {
		if a, b = first(a), first(b); a != b && a.allowed == b.allowed {
			groups[a] = b
		}
	}
	type address struct {
		remote  string
		allowed bool
	}
	with := map[address]*copies{}
	for i := range said.projects {
		p := &said.projects[i]
		remote := deref(p.Remote)
		if remote == "" || said.alone[p.ID] {
			continue
		}
		c := byID[said.rootOf(p.ID)]
		if other, ok := said.automatic[p.ID]; ok && byID[said.rootOf(said.at(other))] != nil && !said.alone[said.at(other)] &&
			(remote == hiddenAddress || said.remoteOf(said.at(other)) == hiddenAddress) {
			unite(c, byID[said.rootOf(said.at(other))])
		}
		if remote == hiddenAddress {
			continue
		}
		key := address{remote, c.allowed}
		if with[key] == nil {
			with[key] = c
		}
		unite(c, with[key])
	}
	members := map[*copies][]*copies{}
	for _, c := range byID {
		members[first(c)] = append(members[first(c)], c)
	}

	change := &joinChange{undo: map[string]string{}, join: map[string]string{}}
	for _, group := range members {
		root := slices.MinFunc(group, func(a, b *copies) int {
			return cmp.Or(falseFirst(a.temporary, b.temporary), falseFirst(a.gone, b.gone), falseFirst(b.before, a.before),
				cmp.Compare(b.lastUsed, a.lastUsed), cmp.Compare(a.root, b.root))
		})
		for _, c := range group {
			if c != root {
				change.join[c.root] = root.root
			}
		}
	}
	for project, other := range said.automatic {
		if change.join[project] == said.at(other) {
			delete(change.join, project)
		} else {
			change.undo[project] = other
		}
	}
	return change, nil
}

func falseFirst(a, b bool) int { return cmp.Compare(flag(a), flag(b)) }

// same is what is stored about two projects being one.
type same struct {
	projects []codingsqlite.ListProjectsWithUseRow
	// former has the project of each folder that was one of its own before.
	former map[string]string
	// byUser has the other project of each one that the user joined, when both are there. automatic
	// has those that Continua joined, as they were stored.
	byUser, automatic map[string]string
	// alone has the projects that the user wants to stay alone. They join others only by the user.
	alone map[string]bool
}

func readSame(ctx context.Context, q *codingsqlite.Queries) (*same, error) {
	projects, err := q.ListProjectsWithUse(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the projects: %w", err)
	}
	rows, err := q.ListSame(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which projects are one: %w", err)
	}
	folders, err := q.ListFormerFolders(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the folders of the projects: %w", err)
	}
	s := &same{projects: projects, former: map[string]string{}, byUser: map[string]string{}, automatic: map[string]string{}, alone: map[string]bool{}}
	for _, row := range folders {
		s.former[row.ID] = deref(row.Project)
	}
	for _, row := range rows {
		other := s.at(row.Other)
		switch {
		case row.Same == 1 && row.Automatic == 1:
			s.automatic[row.Project] = row.Other
		case row.Same == 1:
			if s.isProject(row.Project) && s.isProject(other) && other != row.Project {
				s.byUser[row.Project] = other
			}
		// The user can have said it of two folders with one name, which says nothing about other copies.
		case row.Project == row.Other || !s.isProject(other) || s.remoteOf(other) == s.remoteOf(row.Project):
			s.alone[row.Project] = true
		}
	}
	return s, nil
}

// at returns the project that an id stands for now.
func (s *same) at(id string) string { return cmp.Or(s.former[id], id) }

func (s *same) find(id string) (int, bool) {
	return slices.BinarySearchFunc(s.projects, id, func(p codingsqlite.ListProjectsWithUseRow, id string) int { return cmp.Compare(p.ID, id) })
}

func (s *same) isProject(id string) bool {
	_, there := s.find(id)
	return there
}

func (s *same) remoteOf(id string) string {
	if i, there := s.find(id); there {
		return deref(s.projects[i].Remote)
	}
	return ""
}

// rootOf follows what the user joined.
func (s *same) rootOf(id string) string {
	for range len(s.byUser) {
		other, ok := s.byUser[id]
		if !ok {
			break
		}
		id = other
	}
	return id
}

// readMayTell returns whether agents may get something from one folder.
func readMayTell(ctx context.Context, q *codingsqlite.Queries) (func(id string) bool, error) {
	agents, err := q.ListConsents(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the consents: %w", err)
	}
	rows, err := q.ListProjectConsents(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the consents for projects: %w", err)
	}
	allowed := map[string]bool{}
	for _, row := range rows {
		allowed[row.Project] = true
	}
	return func(id string) bool { return len(agents) > 0 || allowed[id] }, nil
}

// joinedByUser returns the ids of the projects that the user said are one with this one, which is in it.
func (db *DB) joinedByUser(ctx context.Context, id string) ([]string, error) {
	said, err := readSame(ctx, db.q)
	if err != nil {
		return nil, err
	}
	ids, root := []string{id}, said.rootOf(id)
	for i := range said.projects {
		if other := said.projects[i].ID; other != id && said.rootOf(other) == root {
			ids = append(ids, other)
		}
	}
	return ids, nil
}
