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

func TestCodingCleanUp(t *testing.T) {
	const target = "/api/coding/clean-up"
	router, section := newCodingRouter(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	settings := filepath.Join(home, ".claude", "settings.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(settings), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers": {"db": {"command": "/gone/db", "env": {"KEY": "private-key"}}}}`), 0o600))
	section.SetPlaces(&agentsetup.Places{ClaudeFolder: filepath.Dir(settings), ClaudeState: filepath.Join(home, ".claude.json")})
	assert.Equal(t, http.StatusConflict, codingRequestTo(router, http.MethodGet, target, "").Code)

	storeCodingSession(t, section, "s1")
	found := getCoding[CodingCleanUp](t, router, target)
	require.Len(t, found.Items, 1)
	assert.Empty(t, found.Done)
	item := found.Items[0]
	assert.Equal(t, []any{"db", CodingSetupItemKindMcpServer, CodingSetupItemReasonMissing, ClaudeCode}, []any{item.Name, item.Kind, *item.Reason, item.Agent})
	assert.Nil(t, item.Repository)
	assert.Contains(t, *item.Change, "~/.claude/settings.json")
	assert.Empty(t, getCoding[CodingCleanUp](t, router, target+"?agent=codex").Items)

	put := func(body string) CodingSetupResult {
		rec := codingRequestTo(router, http.MethodPut, target, body)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		results := decodeJSONBody[CodingSetupResults](t, rec).Results
		require.Len(t, results, 1)
		return results[0]
	}
	ids := `"ids":["` + item.Id + `"]}`
	done := put(`{"action":"switch_off",` + ids)
	require.NotNil(t, done.Change)
	require.NotNil(t, item.File, "before the change")
	assert.Equal(t, "~/.claude/settings.json", *item.File)
	assert.Equal(t, CodingSetupResult{Id: item.Id, Name: &item.Name, Done: true, Change: done.Change, File: item.File}, done)
	assert.FileExists(t, settings)
	found = getCoding[CodingCleanUp](t, router, target)
	assert.Empty(t, found.Items)
	require.Len(t, found.Done, 1)
	assert.Equal(t, CodingSetupItemStateOff, *found.Done[0].State)
	assert.Equal(t, *done.Change, found.Done[0].Id)
	assert.NotNil(t, found.Done[0].At)

	again := put(`{"action":"switch_off",` + ids)
	assert.False(t, again.Done)
	assert.NotNil(t, again.Problem)
	assert.True(t, put(`{"action":"bring_back","ids":["`+*done.Change+`"]}`).Done)
	assert.NoFileExists(t, settings)
	assert.True(t, put(`{"action":"keep",`+ids).Done)
	assert.Equal(t, CodingSetupItemStateKept, *getCoding[CodingCleanUp](t, router, target).Done[0].State)

	skill := filepath.Join(home, ".claude", "skills", "tides", "SKILL.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(skill), 0o700))
	require.NoError(t, os.WriteFile(skill, []byte("---\ndescription: Reads the tides\n---\n"), 0o600))
	done = put(`{"action":"switch_off_skills","ids":["tides"]}`)
	assert.True(t, done.Done)
	written, err := os.ReadFile(settings)
	require.NoError(t, err)
	assert.Contains(t, string(written), "tides")
	assert.True(t, put(`{"action":"bring_back","ids":["`+*done.Change+`"]}`).Done)
	assert.False(t, put(`{"action":"add_advice","ids":["claim_none"]}`).Done)

	for _, body := range []string{`{"action":"delete",` + ids, `{"action":"keep","ids":[]}`, `{}`} {
		assert.Equal(t, http.StatusBadRequest, codingRequestTo(router, http.MethodPut, target, body).Code, body)
	}
}
