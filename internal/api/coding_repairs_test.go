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

	"github.com/continua-ai/continua/internal/agentsetup"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/testutil"
)

// fakeAgent is a program that writes a new name of the table into the copy that the request names. With an API key it
// says who gave it.
const fakeAgent = `#!/bin/sh
if [ "$1" = auth ]; then echo '{"loggedIn": false, "authMethod": "none"}'; exit 1; fi
file=$(sed -n 's/^Its copy: //p')
sed 's|references/table.md|references/tides.md|' "$file" > "$file.new" && mv "$file.new" "$file"
echo '{"type":"system","subtype":"init","permissionMode":"dontAsk","tools":["Read"],"mcp_servers":[]}'
echo '{"type":"result","subtype":"success","result":"The key ends with '${ANTHROPIC_API_KEY#sk-ant-}'."}'
`

func TestCodingRepairs(t *testing.T) {
	keyring.MockInit()
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("HOME", home)
	for _, name := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN"} {
		t.Setenv(name, "")
	}
	folder := filepath.Join(home, ".claude", "skills", "tides")
	require.NoError(t, os.MkdirAll(filepath.Join(folder, "references"), 0o700))
	file := filepath.Join(folder, "SKILL.md")
	const before = "---\ndescription: Reads the tides\n---\nSee [the table](references/table.md).\n"
	require.NoError(t, os.WriteFile(file, []byte(before), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(folder, "references", "tides.md"), []byte("high\n"), 0o600))
	bin := filepath.Join(home, "bin")
	require.NoError(t, os.Mkdir(bin, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "claude"), []byte(fakeAgent), 0o700)) //nolint:gosec // G306: a program.
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	platformStore := testutil.NewStore(t)
	server := NewServer(platformStore, nil)
	server.coding = coding.NewService(filepath.Join(home, ".continua", "coding.db"))
	server.coding.SetPlaces(&agentsetup.Places{Home: home, ClaudeFolder: filepath.Join(home, ".claude"), ClaudeState: filepath.Join(home, ".claude.json")})
	server.useHelpers("")
	t.Cleanup(func() {
		server.helpers.repairs.Close()
		assert.NoError(t, server.coding.Close())
	})
	router := newProjectRouter(server, platformStore)
	send := func(method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "127.0.0.1:4711"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	refused := func(rec *httptest.ResponseRecorder, status int, code string) {
		t.Helper()
		assert.Equal(t, status, rec.Code, rec.Body.String())
		assert.Contains(t, rec.Body.String(), `"`+code+`"`)
	}
	const helpers, repairs, tides = "/api/coding/helpers", "/api/coding/repairs", `{"kind":"gone","skills":["tides"]}`
	refused(send(http.MethodGet, helpers, ""), http.StatusConflict, "coding_consent_needed")
	refused(send(http.MethodPost, repairs, tides), http.StatusConflict, "coding_consent_needed")
	storeCodingSession(t, server.coding, "s1")

	// Nobody is signed in, until the user gives a key.
	assert.Equal(t, []CodingHelper{{Agent: ClaudeCode, State: CodingHelperStateSignedOut}}, getCoding[CodingHelperList](t, router, helpers).Helpers)
	refused(send(http.MethodPost, repairs, tides), http.StatusConflict, "coding_no_helper")
	refused(codingRequestTo(router, http.MethodPut, helpers+"/claude_code/key", `{"api_key":"sk-ant-12345678"}`), http.StatusForbidden, "remote_change")
	refused(send(http.MethodPut, helpers+"/codex/key", `{"api_key":"sk-ant-12345678"}`), http.StatusBadRequest, "invalid_request")
	rec := send(http.MethodPut, helpers+"/claude_code/key", `{"api_key":"sk-ant-12345678"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.NotContains(t, rec.Body.String(), "12345678")
	helper := decodeJSONBody[CodingHelperList](t, rec).Helpers[0]
	assert.Equal(t, []any{CodingHelperStateReady, CodingHelperPaysApiKey, CodingHelperKeySourceContinua, "5678"}, []any{helper.State, *helper.Pays, *helper.KeySource, *helper.KeyLast4})
	assert.Equal(t, []any{"Sonnet", 5, (*string)(nil)}, []any{*helper.Model, *helper.MaxUsd, helper.Address})
	const files = "/api/coding/repair-files"
	refused(send(http.MethodGet, files+"?skill="+strings.Repeat("a&skill=", 60), ""), http.StatusBadRequest, "invalid_request")
	assert.Equal(t, CodingRepairFileList{Files: []CodingRepairPlace{{Skill: "tides", Path: "~/.claude/skills/tides/SKILL.md"}}, Linked: []string{}},
		getCoding[CodingRepairFileList](t, router, files+"?skill=tides&skill=deploy"))
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", folder}, args...)...).CombinedOutput() //nolint:gosec // G204: a test.
		require.NoError(t, err, string(out))
	}
	git("init", "-q")
	assert.False(t, getCoding[CodingRepairFileList](t, router, files+"?skill=tides").Files[0].InGit, "nobody added it")
	git("add", "SKILL.md")
	assert.True(t, getCoding[CodingRepairFileList](t, router, files+"?skill=tides").Files[0].InGit)
	require.NoError(t, os.WriteFile(file, []byte(before+"\n"), 0o600))
	assert.False(t, getCoding[CodingRepairFileList](t, router, files+"?skill=tides").Files[0].InGit, "Git has another text")
	require.NoError(t, os.WriteFile(file, []byte(before), 0o600))

	refused(codingRequestTo(router, http.MethodPost, repairs, tides), http.StatusForbidden, "remote_change")
	for _, body := range []string{`{"kind":"only_name","skills":["tides"]}`, `{"kind":"gone","skills":[]}`, `{"kind":"gone"}`, `{"kind":"line","skills":["tides"]}`} {
		refused(send(http.MethodPost, repairs, body), http.StatusBadRequest, "invalid_request")
	}
	refused(send(http.MethodPost, repairs, `{"kind":"gone","skills":["deploy"]}`), http.StatusConflict, "coding_nothing_to_repair")
	refused(send(http.MethodPost, repairs, `{"kind":"line","claim":"claim_none"}`), http.StatusConflict, "coding_nothing_to_repair")
	rec = send(http.MethodPost, repairs, tides)
	require.Equal(t, http.StatusAccepted, rec.Code, rec.Body.String())
	started := decodeJSONBody[CodingRepair](t, rec)
	assert.Equal(t, CodingRepairStateWorking, started.State)
	target := repairs + "/" + started.Id
	require.Eventually(t, func() bool {
		return getCoding[CodingRepair](t, router, target).State != CodingRepairStateWorking
	}, 10*time.Second, 20*time.Millisecond)
	ready := getCoding[CodingRepair](t, router, target)
	require.Equal(t, CodingRepairStateReady, ready.State, "%+v", ready)
	assert.Equal(t, "The key ends with 12345678.", *ready.Says)
	require.Len(t, ready.Files, 1)
	assert.Equal(t, CodingRepairFile{Skill: "tides", Path: "~/.claude/skills/tides/SKILL.md", Before: present(before), After: strings.Replace(before, "table.md", "tides.md", 1), InGit: present(true)}, ready.Files[0])
	assert.Equal(t, []CodingRepairFile{}, getCoding[CodingRepairList](t, router, repairs).Repairs[0].Files)

	git("rm", "-q", "--cached", "SKILL.md")
	again := getCoding[CodingRepair](t, router, target).Files[0]
	require.NotNil(t, again.InGit)
	assert.False(t, *again.InGit)

	text := func() string {
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		return string(data)
	}
	refused(send(http.MethodPut, target, `{"action":"undo"}`), http.StatusConflict, "coding_repair_state")
	refused(send(http.MethodPut, target, `{"action":"save","skills":[]}`), http.StatusBadRequest, "invalid_request")
	refused(send(http.MethodPut, target, `{"action":"keep"}`), http.StatusBadRequest, "invalid_request")
	refused(send(http.MethodPut, repairs+"/7", `{"action":"save"}`), http.StatusNotFound, "not_found")
	refused(codingRequestTo(router, http.MethodPut, target, `{"action":"save"}`), http.StatusForbidden, "remote_change")
	assert.Equal(t, before, text())
	rec = send(http.MethodPut, target, `{"action":"save"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	saved := decodeJSONBody[CodingRepair](t, rec)
	assert.Equal(t, CodingRepairStateSaved, saved.State)
	assert.True(t, saved.Files[0].Saved)
	assert.Equal(t, ready.Files[0].After, text())
	refused(send(http.MethodPost, repairs, tides), http.StatusConflict, "coding_nothing_to_repair")

	require.NoError(t, os.WriteFile(file, []byte("Mine.\n"), 0o600))
	refused(send(http.MethodPut, target, `{"action":"undo"}`), http.StatusConflict, "coding_file_changed")
	require.NoError(t, os.WriteFile(file, []byte(ready.Files[0].After), 0o600))
	// Without helpers, what one did can still be undone.
	off := server.helpers
	server.helpers = nil
	assert.Empty(t, getCoding[CodingHelperList](t, router, helpers).Helpers)
	refused(send(http.MethodPost, repairs, tides), http.StatusConflict, "coding_no_helper")
	assert.Len(t, getCoding[CodingRepairList](t, router, repairs).Repairs, 1)
	require.Equal(t, http.StatusOK, send(http.MethodPut, target, `{"action":"undo"}`).Code)
	assert.Equal(t, before, text())
	server.helpers = off
	require.Equal(t, http.StatusOK, send(http.MethodPut, helpers+"/claude_code/key", `{"api_key":""}`).Code)
	assert.Equal(t, CodingHelperStateSignedOut, getCoding[CodingHelperList](t, router, helpers).Helpers[0].State)
}
