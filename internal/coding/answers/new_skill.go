package answers

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
)

// SkillTarget is a skill that somebody has to write for work that came back.
type SkillTarget struct {
	// Subject is the id of the finding, and Says the sentence about it.
	Subject, Says string
	// Project is the folder of the project, and Folder the one for its skills, from there.
	Project, Folder string
	// Draft is what Continua can write from the sessions alone.
	Draft string
	// Taken are the names of other skills and commands, in small letters.
	Taken []string
	// There are the skills and the commands that agents have in the project.
	There []SkillThere
	// Times are some of the times that the work came back, the newest first.
	Times []coding.Repetition
}

// SkillThere is a skill that an agent has already.
type SkillThere struct{ Name, Description string }

// skillsIn returns the skills and the commands that agents have in the project, those of the project first.
func (scope *SetupScope) skillsIn(project string) (there []SkillThere) {
	if scope.Places == nil {
		return nil
	}
	setup := agentsetup.ReadSkills(scope.Places, []string{project})
	items := slices.DeleteFunc(slices.Concat(setup.Items, setup.Commands), func(item agentsetup.Item) bool {
		return item.Kind != agentlog.Skill || item.Skill == nil || item.IsOff
	})
	slices.SortStableFunc(items, func(a, b agentsetup.Item) int {
		return cmp.Or(cmp.Compare(b.Project, a.Project), cmp.Compare(a.Name, b.Name))
	})
	for i := range items {
		one := SkillThere{Name: items[i].Name, Description: strings.Join(strings.Fields(items[i].Skill.Description), " ")}
		if !slices.Contains(there, one) { // Two agents can have the same one.
			there = append(there, one)
		}
	}
	return there
}

func (scope *SetupScope) canWriteSkill(claim *Claim) bool {
	f := claim.finding
	if f == nil || f.Kind != coding.FindingRepeated || f.DraftsOff != "" || claim.StillTrue == coding.NoLonger {
		return false
	}
	project, _ := instructionsFor(claim, scope)
	if project == "" {
		return false
	}
	text := "x" // The folder can be a link out of the project.
	file := agentsetup.Replacement{File: filepath.Join(project, coding.SkillFolder(claim.Agent), "continua-new-skill", "SKILL.md"), Project: project, After: &text}
	return file.Try() == nil
}

// skillNames returns the names of the skills and the commands that a new skill of the project could hide, or that could
// hide it.
func (scope *SetupScope) skillNames(project string) []string {
	folders := []string{filepath.Join(project, ".claude", "skills"), filepath.Join(project, ".claude", "commands"), filepath.Join(project, ".agents", "skills"), filepath.Join(project, ".codex", "skills")}
	if places := scope.Places; places != nil {
		for _, folder := range []string{places.ClaudeFolder, places.CodexFolder} {
			if folder != "" {
				folders = append(folders, filepath.Join(folder, "skills"), filepath.Join(folder, "commands"))
			}
		}
		if places.SharedSkills != "" {
			folders = append(folders, places.SharedSkills)
		}
	}
	var names []string
	for _, folder := range folders {
		entries, _ := os.ReadDir(folder) // Most are not there.
		for _, entry := range entries {
			if name := strings.ToLower(strings.TrimSuffix(entry.Name(), ".md")); !strings.HasPrefix(name, ".") && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return names
}

// SkillTargetOf returns what an agent needs to know to write a skill for a claim, or nil when it can't.
func SkillTargetOf(ctx context.Context, db *coding.DB, scope *SetupScope, id string) (*SkillTarget, error) {
	claim, err := FindClaim(ctx, db, scope, id)
	if err != nil || !scope.canWriteSkill(claim) {
		return nil, err
	}
	draft, err := db.Draft(ctx, claim.finding.ID, coding.SkillDraft)
	if err != nil {
		return nil, err
	}
	times, err := db.Repetitions(ctx, claim.finding)
	if err != nil {
		return nil, err
	}
	project, _ := instructionsFor(claim, scope)
	return &SkillTarget{
		Subject: claim.finding.ID, Says: claim.Says, Project: project, Folder: coding.SkillFolder(claim.Agent), Draft: draft.Files[0].Text, Times: times,
		Taken: scope.skillNames(project), There: scope.skillsIn(project),
	}, nil
}
