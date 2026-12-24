//go:build unix

package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"

	"github.com/continua-ai/continua/internal/agentlog"
	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/madeup"
	"github.com/continua-ai/continua/internal/testutil"
)

func TestCodingCompareRules(t *testing.T) {
	keyring.MockInit()
	home := madeup.Home(t, ".")
	t.Setenv("HOME", home)
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN"} {
		t.Setenv(name, "")
	}
	const agent = `#!/bin/sh
if [ "$1" = auth ]; then echo '{"loggedIn": true, "authMethod": "claude.ai", "subscriptionType": "pro"}'; exit 0; fi
file=$(sed -n 's/^Write the pairs into the new file \(.*\), in your working folder.*/\1/p')
echo '[{"claude":"C1","shared":"S1","kind":"against","why":"Tabs or spaces."}]' > "$file"
echo '{"type":"system","subtype":"init","permissionMode":"dontAsk","tools":["Read"],"mcp_servers":[]}'
echo '{"type":"result","subtype":"success","result":"One pair."}'
`
	bin := filepath.Join(home, "bin")
	require.NoError(t, os.Mkdir(bin, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "claude"), []byte(agent), 0o700)) //nolint:gosec // G306: a program.
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	platformStore := testutil.NewStore(t)
	server := NewServer(platformStore, nil)
	server.coding = coding.NewService(filepath.Join(home, ".continua", "coding.db"))
	server.coding.SetPlaces(&agentsetup.Places{Home: home, ClaudeFolder: filepath.Join(home, ".claude"), ClaudeState: filepath.Join(home, ".claude.json"), CodexFolder: filepath.Join(home, ".codex")})
	server.useHelpers("")
	t.Cleanup(func() {
		server.helpers.repairs.Close()
		assert.NoError(t, server.coding.Close())
	})
	router := newProjectRouter(server, platformStore)
	require.NoError(t, server.coding.Consent(t.Context(), []agentlog.Agent{agentlog.ClaudeCode, agentlog.Codex}, coding.SettingsChange{}))
	project := filepath.Join(home, "shop")
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q", project).Run())
	write := func(name, text string) {
		require.NoError(t, os.WriteFile(filepath.Join(project, name), []byte(text), 0o600))
	}
	write("CLAUDE.md", "- Indent with tabs.\n")
	write("AGENTS.md", "- Two spaces for each level.\n")
	now := time.Now().UTC()
	for i, agent := range []agentlog.Agent{agentlog.ClaudeCode, agentlog.ClaudeCode, agentlog.Codex, agentlog.Codex} {
		storeWork(t, server.coding, agent, project, string(rune('a'+i)), now.Add(-time.Duration(i+1)*time.Hour))
	}
	id := getCoding[CodingSharedSetupList](t, router, "/api/coding/shared-setup").Projects[0].Repository.Id
	setup := func() CodingSharedSetup {
		return getCoding[CodingSharedSetup](t, router, "/api/coding/shared-setup/"+id)
	}
	assert.Equal(t, &CodingComparedRules{CanStart: true}, setup().Compared)
	assert.Empty(t, *setup().Pairs)

	start := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/coding/repairs", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "127.0.0.1:4711"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	assert.Equal(t, http.StatusBadRequest, start(`{"kind":"compare_rules"}`).Code)
	assert.Equal(t, http.StatusConflict, start(`{"kind":"compare_rules","project":"none"}`).Code)
	rec := start(`{"kind":"compare_rules","project":"` + id + `"}`)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	started := decodeJSONBody[CodingRepair](t, rec)
	var work CodingRepair
	require.Eventually(t, func() bool {
		work = getCoding[CodingRepair](t, router, "/api/coding/repairs/"+started.Id)
		return work.State != CodingRepairStateWorking
	}, 10*time.Second, 20*time.Millisecond)
	require.Equal(t, CodingRepairStateReady, work.State, "%+v", work)
	assert.Equal(t, []any{&id, (*string)(nil), (*string)(nil)}, []any{work.Project, work.Claim, work.Line})

	found := setup()
	assert.Equal(t, &CodingComparedRules{CanStart: true, IsDone: true}, found.Compared)
	require.Len(t, *found.Pairs, 1)
	pair := (*found.Pairs)[0]
	assert.Equal(t, []any{Against, "Tabs or spaces.", 1, 1}, []any{*pair.Found, *pair.Why, len(pair.Claude), len(pair.Shared)})
	plan := codingRequestTo(router, http.MethodPost, "/api/coding/shared-setup/"+id+"/plan", `{}`)
	assert.Equal(t, []string{pair.Id}, decodeJSONBody[CodingSharedPlan](t, plan).Open, "the user has to pick")

	// Another rule is not compared, and a rule that changed is in no pair.
	write("CLAUDE.md", "- Indent with tabs of four.\n- Ask first.\n")
	assert.True(t, setup().Compared.IsOld)
	assert.Empty(t, *setup().Pairs)

	// An old answer says nothing about rules that nobody compared.
	write("AGENTS.md", "")
	assert.Equal(t, &CodingComparedRules{}, setup().Compared)

	// Without texts, Continua does not know the folders of the projects.
	hide := true
	require.NoError(t, server.coding.View(func(db *coding.DB) error {
		return db.ChangeSettings(t.Context(), coding.SettingsChange{HideText: &hide})
	}))
	assert.Empty(t, getCoding[CodingSharedSetupList](t, router, "/api/coding/shared-setup").Projects)
	assert.Equal(t, http.StatusConflict, start(`{"kind":"compare_rules","project":"`+id+`"}`).Code)
}
