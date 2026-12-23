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
	assert.NotNil(t, list.Notes)
	assert.NotNil(t, skill.Seen)
	assert.Empty(t, getCoding[CodingSkillList](t, router, target+"?agent=codex").Skills)

	missed := getCoding[CodingMissedList](t, router, target+"/shop%3Atides/missed")
	assert.Equal(t, CodingMissedList{Requests: []CodingMissedRequest{}}, missed)
}
