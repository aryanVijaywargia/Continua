package answers

import (
	"context"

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
	// Times are some of the times that the work came back, the newest first.
	Times []coding.Repetition
}

func (scope *SetupScope) canWriteSkill(claim *Claim) bool {
	f := claim.finding
	if f == nil || f.Kind != coding.FindingRepeated || f.DraftsOff != "" || claim.StillTrue == coding.NoLonger {
		return false
	}
	project, _ := instructionsFor(claim, scope)
	return project != ""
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
	const most = 3
	times, err := db.Repetitions(ctx, claim.finding, most)
	if err != nil {
		return nil, err
	}
	project, _ := instructionsFor(claim, scope)
	return &SkillTarget{
		Subject: claim.finding.ID, Says: claim.Says, Project: project, Folder: coding.SkillFolder(claim.Agent), Draft: draft.Files[0].Text, Times: times,
	}, nil
}
