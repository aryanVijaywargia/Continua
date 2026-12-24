package api

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentsetup"
)

func TestCodingSkills(t *testing.T) {
	const target = "/api/coding/skills"
	router, section := newCodingRouter(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	folder := filepath.Join(home, ".claude", "skills", "tides")
	require.NoError(t, os.MkdirAll(folder, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\ndescription: Reads the tides\n---\nSee [the table](references/table.md).\n"), 0o600))
	section.SetPlaces(&agentsetup.Places{ClaudeFolder: filepath.Join(home, ".claude"), ClaudeState: filepath.Join(home, ".claude.json")})
	assert.Equal(t, http.StatusConflict, codingRequestTo(router, http.MethodGet, target, "").Code)

	storeCodingSession(t, section, "s1")
	list := getCoding[CodingSkillList](t, router, target)
	require.Len(t, list.Skills, 2) // The session had another one, of which there is no file.
	skill := list.Skills[0]
	assert.Equal(t, []any{"tides", Fix, []string{"~/.claude/skills/tides/SKILL.md"}}, []any{skill.Name, skill.Group, skill.Files})
	require.Len(t, skill.Facts, 2)
	assert.Equal(t, CodingSkillFactKindGone, skill.Facts[0].Kind)
	assert.Contains(t, skill.Facts[0].Says, "`references/table.md` in line 4")
	assert.NotNil(t, skill.Facts[0].Do)
	assert.Equal(t, CodingSkillFactKindTooEarly, skill.Facts[1].Kind)
	assert.Equal(t, &CodingSkillOrigin{Kind: CodingSkillOriginKindUser}, skill.Origin)
	require.NotNil(t, skill.StartTokens)
	assert.Equal(t, 5, *skill.StartTokens, "of the 20 letters in its name and description")
	assert.Nil(t, skill.HiddenUse)
	assert.NotNil(t, list.Notes)
	assert.NotNil(t, skill.Seen)
	assert.Empty(t, getCoding[CodingSkillList](t, router, target+"?agent=codex").Skills)

	uses := getCoding[CodingSkillUseList](t, router, "/api/coding/skill-uses")
	assert.Equal(t, 1, uses.SessionCount)
	require.NotEmpty(t, uses.Skills)
	assert.Equal(t, []any{ClaudeCode, 1}, []any{uses.Skills[0].Agent, uses.Skills[0].Sessions})
	assert.NotNil(t, uses.Skills[0].UsedIn)
	assert.NotNil(t, uses.Skills[0].UsesOverTime, "an empty list, and not null")
	assert.Equal(t, CodingSkillUseList{Skills: []CodingSkillUse{}}, getCoding[CodingSkillUseList](t, router, "/api/coding/skill-uses?agent=codex"))

	missed := getCoding[CodingMissedList](t, router, target+"/shop%3Atides/missed")
	assert.Equal(t, CodingMissedList{Requests: []CodingMissedRequest{}}, missed)
}
