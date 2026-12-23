package answers

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
)

// repairable are the faults that an agent can repair in the files of a skill. For SkillOnlyName the files are fine.
var repairable = []string{SkillGone, SkillCommandFails, SkillNoDescription}

// CanRepair reports whether an agent can repair this kind of SkillFact.
func CanRepair(kind string) bool { return slices.Contains(repairable, kind) }

// RepairTarget is one file of a skill with faults that an agent can repair.
type RepairTarget struct {
	Skill string
	// File is the SKILL.md or the command file, with no link in its path, and Shown its path as the user knows it.
	File, Shown string
	// Project is the folder of the project that it is in, or "" for a skill of the user.
	Project string
	// Read are the folders of the projects in which something of it failed, Project first.
	Read []string
	// Faults are the sentences about it.
	Faults []string
}

// ErrLinked reports that the files of all these skills are links to something that no repair may change.
var ErrLinked = errors.New("the skill is a link out of its project")

// RepairTargets finds the files behind the faults of these skills. A skill without a fault has none. linked are the
// skills of which every such file is a link to something that no repair may change.
func RepairTargets(ctx context.Context, db *coding.DB, scope *SetupScope, names []string, now time.Time) (targets []RepairTarget, linked []string, err error) {
	list, files, err := skillsWithFiles(ctx, db, scope, &coding.Filter{}, now)
	if err != nil {
		return nil, nil, err
	}
	for i := range list.Skills {
		advice := &list.Skills[i]
		if !slices.Contains(names, advice.Name) {
			continue
		}
		isLinked, before := false, len(targets)
		var faults, failedIn []string
		has := map[string]bool{}
		for j := range advice.Facts {
			fact := &advice.Facts[j]
			if !CanRepair(fact.Kind) {
				continue
			}
			has[fact.Kind] = true
			if !slices.Contains(faults, fact.Says) {
				faults = append(faults, fact.Says)
			}
			for _, proof := range fact.Proof {
				if at := slices.IndexFunc(scope.Projects, func(p coding.Repository) bool { return p.ID == proof.Project }); at >= 0 {
					failedIn = append(failedIn, scope.Projects[at].Path)
				}
			}
		}
		for _, agent := range []agentlog.Agent{agentlog.ClaudeCode, agentlog.Codex} {
			for _, item := range files[skillOf{agent, advice.Name}] {
				isFaulty := has[SkillGone] && len(item.Skill.Gone) > 0 || has[SkillCommandFails] && len(item.Skill.Commands) > 0 ||
					has[SkillNoDescription] && item.Skill.Description == ""
				file, err := filepath.EvalSymlinks(item.File)
				if item.IsOff || !isFaulty || err != nil || slices.ContainsFunc(targets, func(t RepairTarget) bool { return t.File == file }) {
					continue
				}
				// A project can come from anybody, and a link in it must not lead the agent to a file of the user.
				if filepath.Ext(file) != ".md" || item.Project != "" && !agentsetup.IsInside(item.Project, file) {
					isLinked = true
					continue
				}
				target := RepairTarget{Skill: advice.Name, File: file, Shown: shownFile("", item.File), Project: item.Project, Faults: faults}
				for _, folder := range append([]string{item.Project}, failedIn...) {
					if folder != "" && !slices.Contains(target.Read, folder) {
						target.Read = append(target.Read, folder)
					}
				}
				targets = append(targets, target)
			}
		}
		if isLinked && len(targets) == before {
			linked = append(linked, advice.Name)
		}
	}
	return targets, linked, nil
}
