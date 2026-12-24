package answers

import (
	"context"

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
)

// KindLine is the kind of the repair in which an agent writes the line that a claim asks for.
const KindLine = "line"

// LineTarget is a line for the instruction file that somebody has to write.
type LineTarget struct {
	// Subject is the id of the habit, and Says the sentence about it.
	Subject, Says string
	// Project is the folder of the project, and File its instruction file, which may not be there.
	Project, File string
	// Blocks are some of the cases, the newest first.
	Blocks []coding.HookCase
}

// needsLine reports whether the claim is about something that a line would help with, but Continua has none: a hook blocks
// commands, and works. The same claim can be about another cause later.
func (c *Claim) needsLine() bool {
	return c.Kind == string(coding.HabitRefused) && c.habit != nil && c.habit.ByHook && c.Where == "" &&
		!errorOfHook.MatchString(c.habit.HookSays)
}

// CanWrite reports whether the user's agent can write the line that the claim asks for. scope has all projects.
func (scope *SetupScope) CanWrite(claim *Claim) bool {
	if !claim.needsLine() || claim.StillTrue == coding.NoLonger {
		return false
	}
	project, file := instructionsFor(claim, scope)
	return project != "" && file != "" && agentsetup.Advice(project, file, claim.Change).Try() == nil // Not for a link.
}

// LineTargetOf returns what an agent needs to know to write the line for a claim, or nil when it can't.
func LineTargetOf(ctx context.Context, db *coding.DB, scope *SetupScope, id string) (*LineTarget, error) {
	claim, err := FindClaim(ctx, db, scope, id)
	if err != nil || !scope.CanWrite(claim) {
		return nil, err
	}
	const most = 6
	blocks, err := db.HookCases(ctx, claim.habit, most)
	if err != nil {
		return nil, err
	}
	project, file := instructionsFor(claim, scope)
	return &LineTarget{Subject: SubjectID(claim.ID), Says: claim.Says, Project: project, File: file, Blocks: blocks}, nil
}

// withLines gives the claims that still need one the lines that an agent wrote for them.
func withLines(ctx context.Context, db *coding.DB, claims []Claim) error {
	lines, err := db.WrittenLines(ctx)
	if err != nil {
		return err
	}
	for i := range claims {
		if line := lines[SubjectID(claims[i].ID)]; line != "" && claims[i].needsLine() {
			claims[i].Change, claims[i].Where = line, InstructionFile(claims[i].Agent)
		}
	}
	return nil
}
