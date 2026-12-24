package answers

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
)

const (
	// An agent works in a project when it had sharedSessions sessions there within sharedWithin.
	sharedSessions = 2
	sharedWithin   = 60 * 24 * time.Hour
	// readsShared is the version from which on Claude Code reads an AGENTS.md without a CLAUDE.md.
	readsShared = "2.1.277"
)

// SharedSetup is what the agents of a project have in common.
type SharedSetup struct {
	Project coding.Repository
	Agents  []coding.AgentUse
	Rules   *agentsetup.Instructions
	// Saved is the last change that shared the rules and that is still there, and Kept the wish to leave them as they are.
	Saved, Kept *coding.SetupChange

	places *agentsetup.Places
}

// IsOpen reports whether Continua suggests to share something.
func (s *SharedSetup) IsOpen() bool { return s.Kept == nil && s.Rules.IsOpen() }

// AgentIDs are the agents that work in the project.
func (s *SharedSetup) AgentIDs() []agentlog.Agent {
	ids := make([]agentlog.Agent, len(s.Agents))
	for i := range s.Agents {
		ids[i] = s.Agents[i].Agent
	}
	return ids
}

// Plan says what the files become with these choices.
func (s *SharedSetup) Plan(choices *agentsetup.Choices) (*agentsetup.SharePlan, error) {
	return s.Rules.Plan(s.places, s.AgentIDs(), choices)
}

// SharedSetups reads the rules of the projects in which Claude Code and an agent that reads AGENTS.md work. The first
// ones have something to share.
func SharedSetups(ctx context.Context, db *coding.DB, scope *SetupScope) ([]SharedSetup, error) {
	if scope.Places == nil {
		return nil, nil
	}
	uses, err := db.AgentsIn(ctx, time.Now().Add(-sharedWithin))
	if err != nil {
		return nil, err
	}
	changes, err := db.SetupChanges(ctx)
	if err != nil {
		return nil, err
	}
	var setups []SharedSetup
	for i := range scope.Projects {
		project := &scope.Projects[i]
		if coding.IsChats(project.Path) || project.Temporary {
			continue
		}
		setup := SharedSetup{Project: *project, places: scope.Places}
		for _, use := range uses[project.ID] {
			if use.Sessions >= sharedSessions && (use.Agent == agentlog.ClaudeCode || slices.Contains(agentsetup.ReadsShared, use.Agent)) {
				setup.Agents = append(setup.Agents, use)
			}
		}
		claude := slices.IndexFunc(setup.Agents, func(u coding.AgentUse) bool { return u.Agent == agentlog.ClaudeCode })
		if claude < 0 || len(setup.Agents) < 2 {
			continue
		}
		with := &agentsetup.ShareWith{Agents: setup.AgentIDs(), ClaudeReadsShared: setup.Agents[claude].IsFrom(readsShared)}
		setup.findChanges(changes)
		if setup.Saved != nil {
			with.Last = lastClaude(setup.Saved.Edit)
			with.Advice = adviceIn(changes, project.Path)
		}
		if setup.Rules = agentsetup.ReadInstructions(scope.Places, project.Path, with); setup.Rules != nil {
			setups = append(setups, setup)
		}
	}
	slices.SortStableFunc(setups, func(a, b SharedSetup) int {
		return cmp.Or(-compareBool(a.IsOpen(), b.IsOpen()), b.lastAt().Compare(a.lastAt()), cmp.Compare(a.Project.ID, b.Project.ID))
	})
	return setups, nil
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

func (s *SharedSetup) lastAt() (last time.Time) {
	for i := range s.Agents {
		if s.Agents[i].LastAt.After(last) {
			last = s.Agents[i].LastAt
		}
	}
	return last
}

// findChanges finds what the user decided. changes has the last one first.
func (s *SharedSetup) findChanges(changes []coding.SetupChange) {
	for i := range changes {
		change := &changes[i]
		if change.Kind != coding.KindSharedRules || change.Project != s.Project.Path {
			continue
		}
		switch {
		case change.State == coding.SetupKept && s.Kept == nil:
			s.Kept = change
		case change.State == coding.SetupOff && s.Saved == nil && change.Edit != nil && !change.Edit.IsUndone():
			s.Saved = change
		}
	}
}

// lastClaude is the CLAUDE.md that Continua wrote, or nil when it did not change that one.
func lastClaude(edit *agentsetup.Edit) *string {
	for i := range edit.Files {
		if filepath.Base(edit.Files[i].File) == InstructionFile(agentlog.ClaudeCode) {
			return edit.Files[i].After
		}
	}
	return nil
}

// adviceIn returns the lines that Continua added to the CLAUDE.md of a project.
func adviceIn(changes []coding.SetupChange, project string) (lines []string) {
	for i := range changes {
		if c := &changes[i]; c.Kind == KindAdvice && c.Agent == agentlog.ClaudeCode && c.Project == project {
			lines = append(lines, c.Name)
		}
	}
	return lines
}

// SharedSetupOf is SharedSetups for one project.
func SharedSetupOf(ctx context.Context, db *coding.DB, scope *SetupScope, id string) (*SharedSetup, error) {
	one := *scope
	one.Projects = slices.DeleteFunc(slices.Clone(scope.Projects), func(p coding.Repository) bool { return p.ID != id })
	setups, err := SharedSetups(ctx, db, &one)
	if err != nil {
		return nil, err
	}
	if len(setups) == 0 {
		return nil, coding.ErrNotFound
	}
	return &setups[0], nil
}

// Save writes the files of a plan that the user saw, which token stands for. The change has its way back.
func (s *SharedSetup) Save(ctx context.Context, db *coding.DB, choices *agentsetup.Choices, token string) SetupResult {
	result := SetupResult{ID: s.Project.ID, Name: s.Project.Name}
	plan, err := s.Plan(choices)
	switch {
	case errors.Is(err, agentsetup.ErrCantShare):
		result.Problem = "Continua does not change the files of this project."
		return result
	case err != nil:
		result.Problem = whyNot(err)
		return result
	case plan.Token != token:
		result.Problem = "The files are not as you saw them any more, so Continua changed nothing. Look at them again."
		return result
	case len(plan.Open) > 0:
		result.Problem = "First pick one of each two rules that are about the same thing."
		return result
	case len(plan.Files) == 0:
		result.Problem = "There is nothing to change."
		return result
	}
	edit := plan.Edit(s.Rules)
	result.Change, err = db.SwitchOff(ctx, &coding.SetupChange{
		Item: setupID(coding.KindSharedRules, s.Project.Path, token), Agent: agentlog.ClaudeCode, Kind: coding.KindSharedRules,
		Name: filepath.Base(edit.File), Project: s.Project.Path, Edit: edit,
	})
	result.Problem = whyNot(err)
	if err == nil && s.Kept != nil {
		err = db.BringBack(ctx, s.Kept.ID())
		result.Problem = whyNot(err)
	}
	return result
}

// Keep remembers that the user wants to leave the rules as they are. BringBack suggests it again.
func (s *SharedSetup) Keep(ctx context.Context, db *coding.DB) SetupResult {
	id, err := db.KeepSetup(ctx, &coding.SetupChange{
		Item: setupID(coding.KindSharedRules, s.Project.Path), Agent: agentlog.ClaudeCode, Kind: coding.KindSharedRules,
		Name: InstructionFile(agentlog.Codex), Project: s.Project.Path,
	})
	return SetupResult{ID: s.Project.ID, Name: s.Project.Name, Change: id, Problem: whyNot(err)}
}
