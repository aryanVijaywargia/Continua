package answers

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRepairTargets(t *testing.T) {
	db, scope, s := openSkills(t)
	targetsOf := func(names ...string) []RepairTarget {
		targets, linked, err := RepairTargets(t.Context(), db, scope, names, time.Now())
		require.NoError(t, err)
		assert.Empty(t, linked)
		return targets
	}
	project, err := filepath.EvalSymlinks(s.project)
	require.NoError(t, err)
	targets := targetsOf("release", "bare", "rare", "not-there")
	require.Len(t, targets, 2, "rare has no fault")
	byName := map[string]RepairTarget{targets[0].Skill: targets[0], targets[1].Skill: targets[1]}
	release := byName["release"]
	assert.Equal(t, filepath.Join(project, ".claude/skills/release/SKILL.md"), release.File)
	assert.Equal(t, s.project, release.Project)
	assert.Equal(t, []string{s.project}, release.Read)
	require.Len(t, release.Faults, 2)
	assert.Contains(t, release.Faults[0]+release.Faults[1], "references/rules.md")
	assert.Contains(t, release.Faults[0]+release.Faults[1], "make notes")
	assert.Len(t, byName["bare"].Faults, 1)

	// The agent does not see a description behind a comment.
	s.write(t, "harbor/.claude/skills/bare/SKILL.md", "<!-- By us. -->\n---\ndescription: Use it to tie.\n---\nTie.\n")
	hidden := targetsOf("bare")
	require.Len(t, hidden, 1)
	assert.Contains(t, hidden[0].Faults[0], "a comment stands before it")

	// A link in a project can lead to a private file of the user, or to a secret of the project.
	bare := filepath.Join(s.project, ".claude/skills/bare/SKILL.md")
	require.NoError(t, os.Remove(bare))
	for _, target := range []string{".aws/credentials", "other/SKILL.md", "harbor/.env"} {
		s.write(t, target, "Private.\n")
		require.NoError(t, os.Symlink(filepath.Join(s.root, target), bare))
		targets, linked, err := RepairTargets(t.Context(), db, scope, []string{"bare", "release"}, time.Now())
		require.NoError(t, err)
		assert.Len(t, targets, 1)
		assert.Equal(t, []string{"bare"}, linked, target)
		require.NoError(t, os.Remove(bare))
	}

	// A skill that shows only its name is as the user set it, and one that is off has no fault to repair.
	assert.Empty(t, targetsOf("wanted-short"))
	s.write(t, "harbor/.claude/settings.local.json", `{"skillOverrides": {"release": "off"}}`)
	assert.Empty(t, targetsOf("release"))
	assert.False(t, CanRepair(SkillOnlyName))
}
