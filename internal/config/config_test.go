package config_test

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/continua-ai/continua/internal/ai/llm"
	"github.com/continua-ai/continua/internal/config"
)

func TestLoad_DefaultsHostToLoopback(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("HOST", "")

	cfg, err := config.Load()
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, "127.0.0.1", cfg.Server.Host)
}

// The server takes the next free port only when PORT is not set (#467), so Load says
// whether the port is the default.
func TestLoad_Port(t *testing.T) {
	tests := []struct {
		port        string
		wantPort    string
		wantPortSet bool
	}{
		{port: "", wantPort: "8080"},
		{port: "8080", wantPort: "8080", wantPortSet: true},
		{port: "9000", wantPort: "9000", wantPortSet: true},
	}
	for _, tt := range tests {
		t.Run("PORT="+tt.port, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("PORT", tt.port)

			cfg, err := config.Load()
			require.NoError(t, err)
			assert.Equal(t, tt.wantPort, cfg.Server.Port)
			assert.Equal(t, tt.wantPortSet, cfg.Server.PortSet)
		})
	}
}

// Without DATABASE_URL the platform stores its data in the SQLite file
// $CONTINUA_HOME/continua.db, and the home is ~/.continua by default. With
// DATABASE_URL it uses Postgres and no file (#453).
func TestLoad_PicksTheDatabase(t *testing.T) {
	userHome := t.TempDir()
	cwd, err := os.Getwd()
	require.NoError(t, err)
	tests := []struct {
		name         string
		databaseURL  string
		continuaHome string
		wantPath     string
	}{
		{name: "default home", wantPath: filepath.Join(userHome, ".continua", "continua.db")},
		{name: "CONTINUA_HOME", continuaHome: "/tmp/x", wantPath: filepath.FromSlash("/tmp/x/continua.db")},
		{name: "relative CONTINUA_HOME", continuaHome: "data", wantPath: filepath.Join(cwd, "data", "continua.db")},
		{name: "DATABASE_URL", databaseURL: "postgres://example", continuaHome: "/tmp/x"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", userHome)
			t.Setenv("USERPROFILE", userHome)
			t.Setenv("DATABASE_URL", tt.databaseURL)
			t.Setenv("CONTINUA_HOME", tt.continuaHome)

			cfg, err := config.Load()
			require.NoError(t, err)
			assert.Equal(t, tt.databaseURL, cfg.Database.URL)
			assert.Equal(t, tt.wantPath, cfg.Database.Path)
		})
	}
}

func TestLoad_AllowedHosts(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    []string
		wantErr bool
	}{
		{name: "unset", raw: ""},
		{name: "one host", raw: "continua.example.com", want: []string{"continua.example.com"}},
		{name: "list with spaces and empty entries", raw: " a.example , ,b.example:8443,", want: []string{"a.example", "b.example:8443"}},
		{name: "ipv6 literal", raw: "[fd00::5]", want: []string{"[fd00::5]"}},
		{name: "url rejected", raw: "https://continua.example.com", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("CONTINUA_ALLOWED_HOSTS", tt.raw)

			cfg, err := config.Load()
			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, cfg)
				assert.Contains(t, err.Error(), "CONTINUA_ALLOWED_HOSTS")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, cfg.Server.AllowedHosts)
		})
	}
}

func TestLogLevel(t *testing.T) {
	tests := []struct {
		raw     string
		want    slog.Level
		wantErr bool
	}{
		{raw: "", want: slog.LevelWarn},
		{raw: "debug", want: slog.LevelDebug},
		{raw: "info", want: slog.LevelInfo},
		{raw: "WARN", want: slog.LevelWarn},
		{raw: "error", want: slog.LevelError},
		{raw: "verbose", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			t.Setenv("LOG_LEVEL", tt.raw)

			level, err := config.LogLevel(slog.LevelWarn)
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "LOG_LEVEL")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, level)
		})
	}
}

func TestLoad_RejectsHistoryRetentionWithoutProjectionRetention(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("ENGINE_HISTORY_RETENTION_AFTER", "720h")

	cfg, err := config.Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "ENGINE_HISTORY_RETENTION_AFTER")
	assert.Contains(t, err.Error(), "ENGINE_PROJECTION_RETENTION_AFTER")
}

func TestLoad_RejectsHistoryRetentionNotGreaterThanProjectionRetention(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("ENGINE_PROJECTION_RETENTION_AFTER", "168h")
	t.Setenv("ENGINE_HISTORY_RETENTION_AFTER", "168h")

	cfg, err := config.Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "ENGINE_HISTORY_RETENTION_AFTER")
}

func TestLoad_AllowsProjectionOnlyRetentionAndZeroDisable(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("ENGINE_PROJECTION_RETENTION_AFTER", "168h")
	t.Setenv("ENGINE_HISTORY_RETENTION_AFTER", "0")

	cfg, err := config.Load()
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, 168*time.Hour, cfg.Engine.ProjectionRetentionAfter)
	assert.Zero(t, cfg.Engine.HistoryRetentionAfter)
}

func TestLoad_RejectsUnparseableRetentionDuration(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("ENGINE_PROJECTION_RETENTION_AFTER", "not-a-duration")

	cfg, err := config.Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "ENGINE_PROJECTION_RETENTION_AFTER")
}

func TestLoad_LeaseCompletionGrace(t *testing.T) {
	t.Run("configured duration", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://example")
		t.Setenv("ENGINE_LEASE_COMPLETION_GRACE", "15s")

		cfg, err := config.Load()
		require.NoError(t, err)
		require.NotNil(t, cfg)
		assert.Equal(t, 15*time.Second, cfg.Engine.LeaseCompletionGrace)
	})

	t.Run("default is zero", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://example")
		t.Setenv("ENGINE_LEASE_COMPLETION_GRACE", "")

		cfg, err := config.Load()
		require.NoError(t, err)
		require.NotNil(t, cfg)
		assert.Zero(t, cfg.Engine.LeaseCompletionGrace)
	})

	t.Run("negative duration rejected", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://example")
		t.Setenv("ENGINE_LEASE_COMPLETION_GRACE", "-5s")

		cfg, err := config.Load()
		require.Error(t, err)
		assert.Nil(t, cfg)
		assert.Contains(t, err.Error(), "ENGINE_LEASE_COMPLETION_GRACE")
	})
}

func TestLoad_EngineStartGrace(t *testing.T) {
	for value, want := range map[string]time.Duration{"": 3 * time.Second, "500ms": 500 * time.Millisecond, "0": 0} {
		t.Setenv("ENGINE_START_GRACE", value)
		cfg, err := config.Load()
		require.NoError(t, err)
		assert.Equal(t, want, cfg.Engine.StartGrace, value)
	}
	t.Setenv("ENGINE_START_GRACE", "-1s")
	_, err := config.Load()
	require.ErrorContains(t, err, "ENGINE_START_GRACE")
}

// A loopback bind is open. Any other bind must set CONTINUA_AUTH_TOKEN, and the
// token then applies on every bind (#282). Only the server checks the bind:
// Load, for commands that serve no requests, accepts every HOST.
func TestLoadServer_AuthToken(t *testing.T) {
	tests := []struct {
		name      string
		host      string
		token     string
		wantToken string
		wantErr   bool
	}{
		{name: "default loopback bind needs no token", host: ""},
		{name: "localhost", host: "localhost"},
		{name: "localhost in upper case", host: "LOCALHOST"},
		{name: "host name that folds to localhost", host: "localho\u017ft", wantErr: true},
		{name: "ipv6 loopback", host: "::1"},
		{name: "any 127/8 address", host: "127.0.0.2"},
		{name: "loopback bind with a token", host: "127.0.0.1", token: "s3cret", wantToken: "s3cret"},
		{name: "wildcard bind with a token", host: "0.0.0.0", token: "  s3cret  ", wantToken: "s3cret"},
		{name: "wildcard bind without a token", host: "0.0.0.0", wantErr: true},
		{name: "ipv6 wildcard bind without a token", host: "::", wantErr: true},
		{name: "LAN address without a token", host: "192.168.1.5", wantErr: true},
		{name: "host name without a token", host: "continua.example", wantErr: true},
		{name: "blank token counts as unset", host: "0.0.0.0", token: "   ", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("HOST", tt.host)
			t.Setenv("CONTINUA_AUTH_TOKEN", tt.token)

			loaded, err := config.Load()
			require.NoError(t, err)
			assert.Equal(t, tt.wantToken, loaded.Server.AuthToken)

			cfg, err := config.LoadServer()
			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, cfg)
				assert.Contains(t, err.Error(), "HOST="+tt.host+" is not a loopback address")
				assert.Contains(t, err.Error(), "CONTINUA_AUTH_TOKEN")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantToken, cfg.Server.AuthToken)
		})
	}
}

// CONTINUA_AI_PROVIDER takes every provider that the AI features know.
func TestLoad_AIProviders(t *testing.T) {
	t.Setenv("CONTINUA_HOME", t.TempDir())
	t.Setenv("CONTINUA_AI_PREVIEW", "1")
	t.Setenv("CONTINUA_AI_DISABLED", "")
	for _, spec := range llm.Specs() {
		t.Setenv("CONTINUA_AI_PROVIDER", spec.Name)
		cfg, err := config.Load()
		require.NoError(t, err)
		assert.Equal(t, spec.Name, cfg.AI.Provider)
	}
}

// The /api/ai routes exist only with CONTINUA_AI_PREVIEW, and CONTINUA_AI_DISABLED removes
// them always. With the routes off, the other AI variables are not read.
func TestLoad_AIFlags(t *testing.T) {
	userHome := t.TempDir()
	tests := []struct {
		name     string
		preview  string
		disabled string
		provider string
		want     config.AIConfig
		wantErr  string
	}{
		{name: "off by default"},
		{name: "preview on", preview: "1", provider: "ollama", want: config.AIConfig{
			Enabled: true, Provider: "ollama", Model: "qwen3:8b",
			CredentialsFile: filepath.Join(userHome, ".continua", "credentials.json"),
		}},
		{name: "disabled wins", preview: "1", disabled: "1", provider: "ollama"},
		{name: "a bad provider with the routes off is not read", provider: "acme"},
		{name: "a bad provider", preview: "1", provider: "acme", wantErr: "CONTINUA_AI_PROVIDER"},
		{name: "a bad flag", preview: "yes please", wantErr: "CONTINUA_AI_PREVIEW must be 1 or 0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", userHome)
			t.Setenv("USERPROFILE", userHome)
			t.Setenv("CONTINUA_HOME", "")
			t.Setenv("DATABASE_URL", "")
			t.Setenv("CONTINUA_AI_PREVIEW", tt.preview)
			t.Setenv("CONTINUA_AI_DISABLED", tt.disabled)
			t.Setenv("CONTINUA_AI_PROVIDER", tt.provider)
			t.Setenv("CONTINUA_AI_BASE_URL", "")
			t.Setenv("CONTINUA_AI_MODEL", "qwen3:8b")
			t.Setenv("CONTINUA_AI_FAST_MODEL", "")

			cfg, err := config.Load()
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, cfg.AI)
		})
	}
}

func TestLoad_AIBaseURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("CONTINUA_HOME", t.TempDir())
	t.Setenv("CONTINUA_AI_PREVIEW", "1")
	t.Setenv("CONTINUA_AI_BASE_URL", "http://192.168.1.20:11434/v1")

	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, "http://192.168.1.20:11434/v1", cfg.AI.BaseURL)

	t.Setenv("CONTINUA_AI_BASE_URL", "192.168.1.20:11434")
	_, err = config.Load()
	require.ErrorContains(t, err, "CONTINUA_AI_BASE_URL")
}

func TestLoad_AIChatGPTHome(t *testing.T) {
	t.Setenv("CONTINUA_HOME", t.TempDir())
	t.Setenv("CONTINUA_AI_PREVIEW", "1")
	home := t.TempDir()
	t.Setenv("CONTINUA_AI_CHATGPT_HOME", home)
	cfg, err := config.Load()
	require.NoError(t, err)
	assert.Equal(t, home, cfg.AI.ChatGPTHome)

	t.Setenv("CONTINUA_AI_CHATGPT_HOME", "a/relative/path")
	_, err = config.Load()
	require.ErrorContains(t, err, "CONTINUA_AI_CHATGPT_HOME")
}
