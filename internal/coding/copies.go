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

// joinCopies makes one project of all folders with the same address on a server. It undoes that for
// two whose addresses are not the same any more, and for two of which the user lets Continua read only
// one: a permission never grows because folders were joined. What the user said comes first.
func (db *DB) joinCopies(ctx context.Context) error {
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
	root    string
	ids     []string
	remotes map[string]bool
	// allowed is set when agents may get something from each folder.
	allowed bool
	// These say which one gives a joined project its name: one that is not temporary, that is there,
	// that gave it before, and that was used last.
	temporary, gone, before bool
	lastUsed                int64
}

func planJoins(ctx context.Context, q *codingsqlite.Queries, gone map[string]bool) (*joinChange, error) {
	projects, err := q.ListProjectsWithUse(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the projects: %w", err)
	}
	said, err := readSame(ctx, q)
	if err != nil {
		return nil, err
	}
	mayTell, err := readMayTell(ctx, q)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*copies, len(projects))
	remotes := make(map[string]string, len(projects))
	for i := range projects {
		remotes[projects[i].ID] = deref(projects[i].Remote)
	}
	said.fillRemotes(remotes)
	change := &joinChange{undo: map[string]string{}, join: map[string]string{}}
	var all []*copies
	for i := range projects {
		p := &projects[i]
		root := said.rootOf(p.ID)
		if _, there := remotes[root]; !there {
			continue // The user joined it with a project that is gone, and that can come back.
		}
		c := byID[root]
		if c == nil {
			c = &copies{root: root, remotes: map[string]bool{}, allowed: true}
			byID[root], all = c, append(all, c)
		}
		c.ids, c.allowed, c.lastUsed = append(c.ids, p.ID), c.allowed && mayTell(p.ID), max(c.lastUsed, p.LastUsed)
		if remote := remotes[p.ID]; remote != "" {
			c.remotes[remote] = true
		}
		if p.ID == root {
			c.temporary, c.gone = deref(p.Temporary) == 1, gone[p.ID]
		}
	}
	for _, other := range said.automatic {
		if c := byID[said.at(other)]; c != nil {
			c.before = true
		}
	}
	slices.SortFunc(all, func(a, b *copies) int {
		return cmp.Or(falseFirst(a.temporary, b.temporary), falseFirst(a.gone, b.gone), falseFirst(b.before, a.before),
			cmp.Compare(b.lastUsed, a.lastUsed), cmp.Compare(a.root, b.root))
	})
	var joined []*copies
	for _, c := range all {
		i := slices.IndexFunc(joined, func(to *copies) bool { return to.fits(c, said.apart) })
		if i < 0 {
			joined = append(joined, c)
			continue
		}
		to := joined[i]
		change.join[c.root] = to.root
		to.ids = append(to.ids, c.ids...)
		maps.Copy(to.remotes, c.remotes)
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

// fits reports whether these other copies are of the same project.
func (c *copies) fits(other *copies, apart map[[2]string]bool) bool {
	sameAddress := false
	for remote := range other.remotes {
		sameAddress = sameAddress || c.remotes[remote]
	}
	if !sameAddress || c.allowed != other.allowed {
		return false
	}
	for _, a := range c.ids {
		if slices.ContainsFunc(other.ids, func(b string) bool { return apart[[2]string{a, b}] }) {
			return false
		}
	}
	return true
}

// same is what is stored about two projects being one.
type same struct {
	// former has the project of each folder that was one of its own before.
	former map[string]string
	// byUser and automatic have the other project of each one that is joined, as it was stored.
	byUser, automatic map[string]string
	// apart has both orders of two projects that the user keeps apart.
	apart map[[2]string]bool
}

func readSame(ctx context.Context, q *codingsqlite.Queries) (*same, error) {
	rows, err := q.ListSame(ctx)
	if err != nil {
		return nil, fmt.Errorf("read which projects are one: %w", err)
	}
	folders, err := q.ListFormerFolders(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the folders of the projects: %w", err)
	}
	s := &same{former: map[string]string{}, byUser: map[string]string{}, automatic: map[string]string{}, apart: map[[2]string]bool{}}
	for _, row := range folders {
		s.former[row.ID] = deref(row.Project)
	}
	for _, row := range rows {
		switch {
		case row.Same == 0:
			a, b := s.at(row.Project), s.at(row.Other)
			s.apart[[2]string{a, b}], s.apart[[2]string{b, a}] = true, true
		case row.Automatic == 1:
			s.automatic[row.Project] = row.Other
		case s.at(row.Project) == row.Project && s.at(row.Other) != row.Project:
			s.byUser[row.Project] = row.Other
		}
	}
	return s, nil
}

// at returns the project that an id stands for now.
func (s *same) at(id string) string { return cmp.Or(s.former[id], id) }

// rootOf follows what the user joined.
func (s *same) rootOf(id string) string {
	for range len(s.byUser) {
		other, ok := s.byUser[id]
		if !ok {
			break
		}
		id = s.at(other)
	}
	return id
}

// fillRemotes gives two projects that are joined already one address when that of one is not known any
// more, as after the user hid all text: they stay joined.
func (s *same) fillRemotes(remotes map[string]string) {
	for _, project := range slices.Sorted(maps.Keys(s.automatic)) {
		if other := s.at(s.automatic[project]); remotes[other] == "" {
			remotes[other] = remotes[project]
		}
	}
	for project, other := range s.automatic {
		other = s.at(other)
		if _, there := remotes[other]; there && remotes[other] == "" {
			remotes[other] = "unknown " + other
		}
		if _, there := remotes[project]; there && remotes[project] == "" {
			remotes[project] = remotes[other]
		}
	}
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
	for _, other := range slices.Sorted(maps.Keys(said.byUser)) {
		for _, one := range []string{other, said.at(said.byUser[other])} {
			if said.rootOf(one) == root && !slices.Contains(ids, one) {
				ids = append(ids, one)
			}
		}
	}
	return ids, nil
}
