//go:build unix

package helper

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/agentsetup"
)

// fakeClaude makes a program that answers `auth status` with this text, and else does the script.
func fakeClaude(t *testing.T, home, status, script string) *Claude {
	t.Helper()
	program := put(t, home, "bin/claude", "#!/bin/sh\nif [ \"$1\" = auth ]; then echo '"+status+"'; echo asked >> "+home+"/asked; exit 1; fi\n"+script+"\n")
	require.NoError(t, os.Chmod(program, 0o700)) //nolint:gosec // G302: a program.
	claude := NewClaude(&agentsetup.Places{Home: home, ClaudeFolder: filepath.Join(home, ".claude")}, noKey)
	claude.found = program
	return claude
}

const (
	signedOut = `{"loggedIn": false, "authMethod": "none"}`
	onPlan    = `{"loggedIn": true, "authMethod": "claude.ai", "email": "dev@example.com"}`
	started   = `{"type":"system","subtype":"init","permissionMode":"dontAsk","tools":["Read","Edit"],"mcp_servers":[]}`
)

func TestStatus(t *testing.T) {
	for name, tt := range map[string]struct {
		says, settings, env, key string
		want                     Status
	}{
		"signed out":              {says: signedOut, want: Status{State: SignedOut}},
		"no answer":               {says: "What?", want: Status{State: SignedOut}},
		"a plan":                  {says: onPlan, key: "sk-1", want: Status{State: Ready, Pays: PaysPlan}},
		"a token of a plan":       {says: `{"loggedIn": true, "authMethod": "oauth_token"}`, want: Status{State: Ready, Pays: PaysPlan}},
		"a key of its own":        {says: `{"loggedIn": true, "authMethod": "api_key"}`, key: "sk-1", want: Status{State: Ready, Pays: PaysAPIKey, KeySource: KeyOfAgent}},
		"a cloud":                 {says: `{"loggedIn": true, "authMethod": "third_party"}`, want: Status{State: Ready, Pays: PaysOther}},
		"our key":                 {says: signedOut, key: "sk-1", want: Status{State: Ready, Pays: PaysAPIKey, KeySource: KeyOfContinua}},
		"a token in the settings": {says: signedOut, settings: `{"env": {"ANTHROPIC_AUTH_TOKEN": "t"}}`, want: Status{State: Ready, Pays: PaysOther}},
		"a proxy": {
			says: onPlan, settings: `{"env": {"ANTHROPIC_AUTH_TOKEN": "t", "ANTHROPIC_BASE_URL": "http://dev:secret@127.0.0.1:8317/v1?key=secret", "ANTHROPIC_DEFAULT_SONNET_MODEL": "gpt-x"}}`,
			want: Status{State: Ready, Pays: PaysOther, Address: "127.0.0.1:8317", Model: "gpt-x"},
		},
		"a plan through a proxy": {says: onPlan, settings: `{"env": {"ANTHROPIC_BASE_URL": "https://gate.example.com"}}`, want: Status{State: Ready, Pays: PaysOther, Address: "gate.example.com"}},
		"the plan of a company":  {says: `{"loggedIn": true, "authMethod": "claude.ai", "subscriptionType": "enterprise"}`, want: Status{State: Ready, Pays: PaysOther}},
		"a broken address":       {says: onPlan, settings: `{"env": {"ANTHROPIC_BASE_URL": "https://sk-secret/x@gate.example.com"}}`, want: Status{State: Ready, Pays: PaysOther, Address: "another address"}},
		"the usual address":      {says: onPlan, settings: `{"env": {"ANTHROPIC_BASE_URL": "https://api.anthropic.com"}}`, want: Status{State: Ready, Pays: PaysPlan}},
		"a program for the key":  {says: signedOut, settings: `{"apiKeyHelper": "echo k"}`, want: Status{State: Ready, Pays: PaysAPIKey, KeySource: KeyOfAgent}},
	} {
		t.Run(name, func(t *testing.T) {
			home := newHome(t)
			if tt.settings != "" {
				put(t, home, ".claude/settings.json", tt.settings)
			}
			claude := fakeClaude(t, home, tt.says, "exit 1")
			claude.key = func(context.Context) (string, error) { return tt.key, nil }
			tt.want.Agent = "claude_code"
			if tt.want.Model == "" {
				tt.want.Model = "Sonnet"
			}
			for range 2 {
				status, err := claude.Status(t.Context())
				require.NoError(t, err)
				assert.Equal(t, tt.want, status)
			}
			wantLimit := maxDollars
			if tt.want.State != Ready || tt.want.Pays == PaysPlan {
				wantLimit = 0
			}
			assert.Equal(t, wantLimit, tt.want.Limit())
			if asked, err := os.ReadFile(filepath.Join(home, "asked")); err == nil {
				assert.Equal(t, "asked\n", string(asked), "only one time in a minute")
			}
		})
	}
	home := newHome(t)
	t.Setenv("PATH", home)
	status, err := NewClaude(&agentsetup.Places{Home: home, ClaudeFolder: filepath.Join(home, ".claude")}, noKey).Status(t.Context())
	require.NoError(t, err)
	if _, err := os.Stat("/usr/local/bin/claude"); err != nil {
		assert.Equal(t, Status{Agent: "claude_code", State: Missing}, status)
	}
}

func TestRun(t *testing.T) {
	const done = `{"type":"result","subtype":"success","is_error":false,"result":"I did it. "}`
	for name, tt := range map[string]struct{ script, says, problem string }{
		"done":            {"cat > got; echo '" + started + "'; echo '" + done + "'", "I did it.", ""},
		"at a limit":      {"echo '" + started + `'; echo '{"type":"result","subtype":"success","is_error":true,"result":"You hit your weekly limit"}'; exit 1`, "", "It says: You hit your weekly limit"},
		"extra usage":     {"echo '" + started + `'; echo '{"type":"rate_limit_event","rate_limit_info":{"isUsingOverage":true}}'; sleep 30`, "", "The limit of your plan is used up"},
		"too many steps":  {"echo '" + started + `'; echo '{"type":"result","subtype":"error_max_turns"}'`, "", "too many steps"},
		"other rights":    {`echo '{"type":"system","subtype":"init","permissionMode":"dontAsk","tools":["Bash"]}'; sleep 30`, "", "more rights"},
		"an old version":  {"echo 'error: unknown option' >&2; exit 1", "", "unknown option"},
		"half a sentence": {"echo '" + started + `'; printf '{"type":"resu'`, "", "stopped without a result"},
	} {
		t.Run(name, func(t *testing.T) {
			home := newHome(t)
			work := filepath.Join(home, "work")
			require.NoError(t, os.Mkdir(work, 0o700))
			claude := fakeClaude(t, home, onPlan, tt.script)
			began := time.Now()
			says, err := claude.Run(t.Context(), &Task{Folder: work, Prompt: "Do it."})
			assert.Less(t, time.Since(began), 15*time.Second)
			assert.Equal(t, tt.says, says)
			if tt.problem == "" {
				require.NoError(t, err)
				got, err := os.ReadFile(filepath.Join(work, "got"))
				require.NoError(t, err)
				assert.Equal(t, "Do it.", string(got))
				return
			}
			var problem Problem
			require.ErrorAs(t, err, &problem)
			assert.Contains(t, err.Error(), tt.problem)
		})
	}

	// The agent can write a file in another way after a no, so its words come too.
	for file, want := range map[string]error{"/line.md": ErrWriteRefused, "/../other/line.md": nil} {
		home := newHome(t)
		denied := fmt.Sprintf(`{"type":"result","subtype":"success","result":"I could not.","permission_denials":[{"tool_name":"Write","tool_input":{"file_path":%q}}]}`, filepath.Join(home, file))
		says, err := fakeClaude(t, home, onPlan, "echo '"+denied+"'").Run(t.Context(), &Task{Folder: home})
		require.ErrorIs(t, err, want)
		assert.Equal(t, "I could not.", says)
	}

	// Only a plan has no limit in dollars: a cloud can cost money too.
	for says, isLimited := range map[string]bool{onPlan: false, `{"loggedIn": true, "authMethod": "third_party"}`: true} {
		home := newHome(t)
		_, err := fakeClaude(t, home, says, `echo "$@" > got; echo '`+done+"'").Run(t.Context(), &Task{Folder: home})
		require.NoError(t, err)
		got, err := os.ReadFile(filepath.Join(home, "got"))
		require.NoError(t, err)
		assert.Equal(t, isLimited, strings.Contains(string(got), "--max-budget-usd 5"), says)
	}

	home := newHome(t)
	_, err := fakeClaude(t, home, signedOut, "exit 1").Run(t.Context(), &Task{Folder: home})
	require.ErrorIs(t, err, ErrNotReady)
	ctx, stop := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, stop)
	_, err = fakeClaude(t, home, onPlan, "sleep 30").Run(ctx, &Task{Folder: home})
	require.ErrorIs(t, err, context.Canceled)
}

func TestEnvironmentOf(t *testing.T) {
	got := environmentOf([]string{
		"HOME=/home/dev", "PATH=/bin", "CLAUDECODE=1", "CLAUDE_CODE_ENTRYPOINT=cli", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CONFIG_DIR=/c", "AWS_PROFILE=work",
	}, "/opt/claude/claude", &settings{Env: map[string]any{"HTTPS_PROXY": "http://proxy", "CLAUDE_CODE_SOMETHING": 1}}, "sk-1")
	for _, variable := range []string{"HOME=/home/dev", "PATH=/opt/claude:/bin", "CLAUDE_CODE_USE_BEDROCK=1", "CLAUDE_CONFIG_DIR=/c", "AWS_PROFILE=work", "HTTPS_PROXY=http://proxy", "ANTHROPIC_API_KEY=sk-1"} {
		assert.Contains(t, got, variable)
	}
	assert.False(t, slices.ContainsFunc(got, func(v string) bool {
		return strings.HasPrefix(v, "CLAUDECODE=") || strings.HasPrefix(v, "CLAUDE_CODE_ENTRYPOINT=") || strings.HasPrefix(v, "CLAUDE_CODE_SOMETHING=")
	}))
}
