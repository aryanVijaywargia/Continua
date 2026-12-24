package answers

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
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
	// Skills are those of the project. SavedSkills and KeptSkills are as Saved and Kept.
	Skills                  *agentsetup.ProjectSkills
	SavedSkills, KeptSkills *coding.SetupChange

	places *agentsetup.Places
	// compared is what an agent said about the rules, or nil.
	compared *ComparedRules
}

// IsOpen reports whether Continua suggests to share something.
func (s *SharedSetup) IsOpen() bool { return s.HasOpenRules() || s.OpenSkills() > 0 }

// HasOpenRules reports whether Continua suggests to share the rules.
func (s *SharedSetup) HasOpenRules() bool { return s.Kept == nil && s.Rules.IsOpen() }

// OpenSkills is how many skills Continua suggests to share.
func (s *SharedSetup) OpenSkills() (open int) {
	for i := range s.Skills.Skills {
		if skill := &s.Skills.Skills[i]; skill.CanShare() && !s.IsLeft(skill.Name) {
			open++
		}
	}
	return open
}

// IsLeft reports whether the user wants to leave a skill with the agents that have it.
func (s *SharedSetup) IsLeft(skill string) bool {
	return s.KeptSkills != nil && slices.Contains(sharedNames(s.KeptSkills), skill)
}

// LeftSkills is KeptSkills while the user could still share one of them.
func (s *SharedSetup) LeftSkills() *coding.SetupChange {
	if slices.ContainsFunc(s.Skills.Skills, func(skill agentsetup.ProjectSkill) bool { return skill.CanShare() && s.IsLeft(skill.Name) }) { //nolint:gocritic // hugeParam: slices.ContainsFunc takes it by value.
		return s.KeptSkills
	}
	return nil
}

// sharedNames are the skills of a change. The name of a folder has no line end in it.
func sharedNames(change *coding.SetupChange) []string { return strings.Split(change.Name, "\n") }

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

// SharedSetups reads the rules and the skills of the projects in which Claude Code and an agent that reads AGENTS.md work. The first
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
	lines, err := db.WrittenLines(ctx)
	if err != nil {
		return nil, err
	}
	var setups []SharedSetup
	for i := range scope.Projects {
		project := &scope.Projects[i]
		if coding.IsChats(project.Path) || project.Temporary {
			continue
		}
		setup := SharedSetup{Project: *project, places: scope.Places, compared: comparedIn(lines[coding.CompareSubject(project.ID)])}
		for _, use := range uses[project.ID] {
			if use.Sessions >= sharedSessions && (use.Agent == agentlog.ClaudeCode || slices.Contains(agentsetup.ReadsShared, use.Agent)) {
				setup.Agents = append(setup.Agents, use)
			}
		}
		claude := slices.IndexFunc(setup.Agents, func(u coding.AgentUse) bool { return u.Agent == agentlog.ClaudeCode })
		if claude < 0 || len(setup.Agents) < 2 {
			continue
		}
		with := &agentsetup.ShareWith{Agents: setup.AgentIDs(), ClaudeReadsShared: setup.Agents[claude].IsFrom(readsShared), Found: setup.compared.pairs()}
		setup.findChanges(changes)
		if setup.Saved != nil {
			with.Last = lastClaude(setup.Saved.Edit)
			with.Advice = adviceIn(changes, project.Path)
		}
		setup.Rules = agentsetup.ReadInstructions(scope.Places, project.Path, with)
		if setup.Skills = (&agentsetup.ProjectSkills{}); setup.Rules.State != agentsetup.SharedByTool {
			setup.Skills = agentsetup.ReadProjectSkills(scope.Places, project.Path, with.Agents)
		}
		if setup.Rules.State != agentsetup.NoRules || len(setup.Skills.Skills) > 0 {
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
		saved, kept := &s.Saved, &s.Kept
		switch {
		case change.Project != s.Project.Path:
			continue
		case change.Kind == coding.KindSharedSkills:
			saved, kept = &s.SavedSkills, &s.KeptSkills
		case change.Kind != coding.KindSharedRules:
			continue
		}
		switch {
		case change.State == coding.SetupKept && *kept == nil:
			*kept = change
		case change.State == coding.SetupOff && *saved == nil && change.Edit != nil && !change.Edit.IsUndone():
			*saved = change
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

// nameOf is what the user sees of a change.
func nameOf(change *coding.SetupChange) string {
	if change.Kind == coding.KindSharedSkills {
		return strings.Join(sharedNames(change), ", ")
	}
	return change.Name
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

// SaveSkills gives these skills to all agents. Token stands for the files that the user saw, and picks says which one
// of two folders stays.
func (s *SharedSetup) SaveSkills(ctx context.Context, db *coding.DB, names []string, picks map[string]agentsetup.Pick, token string) SetupResult {
	result := SetupResult{ID: s.Project.ID, Name: s.Project.Name}
	if s.Skills.Token != token {
		result.Problem = "The skills are not as you saw them any more, so Continua changed nothing. Look at them again."
		return result
	}
	edit, err := s.Skills.Share(names, picks)
	if errors.Is(err, agentsetup.ErrCantShare) {
		result.Problem = "Continua can't share one of these skills."
		return result
	}
	if err == nil {
		result.Change, err = db.SwitchOff(ctx, &coding.SetupChange{
			Item: setupID(coding.KindSharedSkills, s.Project.Path, token), Agent: agentlog.ClaudeCode, Kind: coding.KindSharedSkills,
			Name: strings.Join(names, "\n"), Project: s.Project.Path, Edit: edit,
		})
	}
	if err == nil {
		err = s.leaveOnly(ctx, db, names)
	}
	result.Problem = whyNot(err)
	return result
}

// leaveOnly takes the skills that all agents have now out of those that the user left.
func (s *SharedSetup) leaveOnly(ctx context.Context, db *coding.DB, shared []string) error {
	if s.KeptSkills == nil {
		return nil
	}
	before := sharedNames(s.KeptSkills)
	left := slices.DeleteFunc(slices.Clone(before), func(name string) bool { return slices.Contains(shared, name) })
	switch len(left) {
	case len(before):
		return nil
	case 0:
		return db.BringBack(ctx, s.KeptSkills.ID())
	}
	_, err := s.keepSkills(ctx, db, left)
	return err
}

func (s *SharedSetup) keepSkills(ctx context.Context, db *coding.DB, names []string) (string, error) {
	return db.KeepSetup(ctx, &coding.SetupChange{
		Item: setupID(coding.KindSharedSkills, s.Project.Path), Agent: agentlog.ClaudeCode, Kind: coding.KindSharedSkills,
		Name: strings.Join(names, "\n"), Project: s.Project.Path,
	})
}

// KeepSkills remembers that the user wants to leave these skills with the agents that have them, besides those of before.
func (s *SharedSetup) KeepSkills(ctx context.Context, db *coding.DB, names []string) SetupResult {
	result := SetupResult{ID: s.Project.ID, Name: s.Project.Name}
	var left []string
	for i := range s.Skills.Skills {
		skill := &s.Skills.Skills[i]
		if skill.CanShare() && (slices.Contains(names, skill.Name) || s.IsLeft(skill.Name)) {
			left = append(left, skill.Name)
		}
	}
	if len(left) == 0 {
		result.Problem = "There is nothing to leave."
		return result
	}
	id, err := s.keepSkills(ctx, db, left)
	result.Change, result.Problem = id, whyNot(err)
	return result
}
