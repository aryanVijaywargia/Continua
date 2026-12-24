package coding

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
)

// The kinds of the changes that give the agents of a project the same: one file with rules, and links to skills.
const (
	KindSharedRules  = "shared_rules"
	KindSharedSkills = "shared_skills"
)

// AgentUse is how much an agent worked in a project.
type AgentUse struct {
	Agent    agentlog.Agent
	Sessions int
	LastAt   time.Time
	// Version is that of the last session, or "".
	Version string
}

// IsFrom reports whether the agent has this version or a newer one.
func (u *AgentUse) IsFrom(version string) bool {
	return u.Version != "" && compareVersions(u.Version, version) >= 0
}

// AgentsIn returns the agents that worked in each project since then, by the id of the project. The one with the most
// sessions comes first.
func (db *DB) AgentsIn(ctx context.Context, since time.Time) (map[string][]AgentUse, error) {
	all, err := db.allSessions(ctx)
	if err != nil {
		return nil, err
	}
	in := map[string][]AgentUse{}
	for i := range all {
		s := &all[i]
		if s.Repository.ID == "" || s.LastActivity.Before(since) || s.inTemporary {
			continue
		}
		uses := in[s.Repository.ID]
		at := slices.IndexFunc(uses, func(u AgentUse) bool { return u.Agent == s.Agent })
		if at < 0 {
			at, uses = len(uses), append(uses, AgentUse{Agent: s.Agent})
		}
		use := &uses[at]
		use.Sessions++
		if s.LastActivity.After(use.LastAt) {
			use.LastAt, use.Version = s.LastActivity, s.AgentVersion
		}
		in[s.Repository.ID] = uses
	}
	for _, uses := range in {
		slices.SortFunc(uses, func(a, b AgentUse) int {
			return cmp.Or(cmp.Compare(b.Sessions, a.Sessions), cmp.Compare(a.Agent, b.Agent))
		})
	}
	return in, nil
}

// shared adds the changes that gave the agents of a project the same rules, for each agent that works there.
func (f *changeFinder) shared(rows []SetupChange) {
	for i := range rows {
		row := &rows[i]
		if row.Kind != KindSharedRules || row.State == SetupKept {
			continue
		}
		project := f.repositoryIn(row.Project)
		for agent, sessions := range f.byAgent {
			isUsed := slices.ContainsFunc(sessions, func(s *Session) bool {
				return s.Repository.ID == project.ID && (row.State == SetupOff || !s.StartedAt.Before(row.At) && s.StartedAt.Before(row.UndoneAt))
			})
			if isUsed {
				change := &Change{Kind: ChangeInstructions, Agent: agent, From: row.At, At: row.At, Until: row.UndoneAt, Names: []Changed{{"file", row.Name}}}
				f.add(change, []Repository{project})
			}
		}
	}
}
