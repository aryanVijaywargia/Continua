package coding

import (
	"cmp"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
)

// StandsAlone reports whether enough sessions show the change without any other one. A suggestion is judged by
// its own problem, whatever came beside it.
func (c *Change) StandsAlone() bool {
	return len(c.Answered) > 0 || !c.Crowded && min(c.Before, c.After) >= comparedSessions
}

// closeTogether returns the changes with fewer than comparedSessions sessions between them, so that nobody can
// tell what each one did. One that is close to no other is in no group. A group takes togetherFor at most, and
// what would make it longer is in another one. No number of a session has a part in that, or a group could end where
// chance made it look good. Where that parts changes that came close together, the sessions between the two
// groups are too few for an answer in the projects that both are in.
func closeTogether(changes []*Change, sessions map[agentlog.Agent][]*Session) (groups [][]*Change) {
	rest := slices.Clone(changes)
	slices.SortFunc(rest, func(a, b *Change) int { return cmp.Or(a.From.Compare(b.From), cmp.Compare(a.ID, b.ID)) })
	for len(rest) > 0 {
		group := []*Change{rest[0]}
		rest = rest[1:]
		for i := 0; i < len(group); i++ { // Each can bring others.
			c := group[i]
			rest = slices.DeleteFunc(rest, func(other *Change) bool {
				isIt := other.At.Sub(group[0].From) <= togetherFor && c.meets(other) && c.isCloseTo(other, sessions[c.Agent])
				if isIt {
					group = append(group, other)
				}
				return isIt
			})
		}
		if len(group) > 1 {
			slices.SortFunc(group, func(a, b *Change) int { return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.ID, b.ID)) })
			groups = append(groups, group)
		}
	}
	return groups
}

// isCloseTo reports whether fewer than comparedSessions ran between the two, in the projects that both are in.
func (c *Change) isCloseTo(other *Change, sessions []*Session) bool {
	first, second := c, other
	if second.From.Before(first.From) {
		first, second = second, first
	}
	from, _ := slices.BinarySearchFunc(sessions, first.At, func(s *Session, at time.Time) int { return s.StartedAt.Compare(at) })
	between := 0
	for _, s := range sessions[from:] {
		if between >= comparedSessions || !s.StartedAt.Before(second.From) {
			break
		}
		between += int(flag(!s.Live && s.LastActivity.Before(second.From) && first.isIn(s) && second.isIn(s)))
	}
	return between < comparedSessions
}

func (c *Change) isIn(s *Session) bool { return c.projects == nil || c.projects[s.Repository.ID] }

// asOne makes one change of all in the group, from the first to the last.
func asOne(group []*Change) *Change {
	first := group[0]
	c := &Change{Kind: ChangeSeveral, Agent: first.Agent, From: first.From, At: first.At, projects: map[string]bool{}}
	for _, part := range group {
		if part.From.Before(c.From) {
			c.From = part.From
		}
		if part.At.After(c.At) {
			c.At = part.At
		}
		switch {
		case part.projects == nil:
			c.projects = nil
		case c.projects != nil:
			maps.Copy(c.projects, part.projects)
		}
		if part.outside {
			c.elsewhere = append(c.elsewhere, part)
		} else {
			c.Together = append(c.Together, part)
		}
	}
	c.Elsewhere = len(c.elsewhere)
	switch {
	case c.projects == nil:
		c.Scope = ScopeAllProjects
	case len(c.projects) > 1:
		c.Scope = ScopeSomeProjects
	default:
		c.Scope, c.Repository = first.Scope, first.Repository
	}
	c.ID = "effect_" + idOf(string(c.Kind), string(c.Agent), strconv.FormatInt(c.From.UnixMicro(), 10), strconv.FormatInt(c.At.UnixMicro(), 10), first.ID)
	return c
}

// Is reports whether the change, or one of several, is of one of the kinds. The filter plays no part, or the
// same change would get another answer in another view.
func (c *Change) Is(kinds ...ChangeKind) bool {
	return slices.Contains(kinds, c.Kind) || slices.ContainsFunc(slices.Concat(c.Together, c.elsewhere), func(part *Change) bool { return part.Is(kinds...) })
}

// takenBack is when the user took the change back, or the first of several, or zero.
func (c *Change) takenBack() (at time.Time) {
	for _, part := range slices.Concat(c.Together, c.elsewhere) {
		if part.Until.After(c.At) && (at.IsZero() || part.Until.Before(at)) {
			at = part.Until
		}
	}
	return cmp.Or(at, c.Until)
}
