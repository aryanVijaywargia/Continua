package config_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

func TestLoad_RejectsInvalidTrueAsyncDefault(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("INGEST_TRUE_ASYNC_DEFAULT", "definitely")

	cfg, err := config.Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "INGEST_TRUE_ASYNC_DEFAULT")
}

func TestLoad_RejectsInvalidWorkerCount(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("RIVER_QUEUE_INGEST_WORKERS", "-1")

	cfg, err := config.Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "RIVER_QUEUE_INGEST_WORKERS")
}

func TestLoad_RiverFetchCooldown(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{name: "default", raw: "", want: 2 * time.Millisecond},
		{name: "override", raw: "25ms", want: 25 * time.Millisecond},
		{name: "river minimum accepted", raw: "1ms", want: time.Millisecond},
		{name: "poll interval accepted", raw: "1s", want: time.Second},
		{name: "below river minimum rejected", raw: "999us", wantErr: true},
		{name: "above poll interval rejected", raw: "1001ms", wantErr: true},
		{name: "zero rejected", raw: "0s", wantErr: true},
		{name: "negative rejected", raw: "-1ms", wantErr: true},
		{name: "unparseable rejected", raw: "fast", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("DATABASE_URL", "postgres://example")
			t.Setenv("RIVER_FETCH_COOLDOWN", tt.raw)

			cfg, err := config.Load()
			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, cfg)
				assert.Contains(t, err.Error(), "RIVER_FETCH_COOLDOWN")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, cfg.Jobs.FetchCooldown)
		})
	}
}

func TestLogLevel(t *testing.T) {
	tests := []struct {
		raw     string
		want    slog.Level
		wantErr bool
	}{
		{raw: "", want: slog.LevelInfo},
		{raw: "debug", want: slog.LevelDebug},
		{raw: "info", want: slog.LevelInfo},
		{raw: "WARN", want: slog.LevelWarn},
		{raw: "error", want: slog.LevelError},
		{raw: "verbose", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			t.Setenv("LOG_LEVEL", tt.raw)

			level, err := config.LogLevel()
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

func TestLocalSingleUserModeDefaultsDisabled(t *testing.T) {
	t.Run("unset environment leaves local single-user mode off", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://example")
		t.Setenv("LOCAL_SINGLE_USER_MODE", "")

		cfg, err := config.Load()
		require.NoError(t, err)
		require.NotNil(t, cfg)
		assert.False(t, cfg.LocalSingleUserMode)
	})

	t.Run("explicit opt-in enables local single-user mode", func(t *testing.T) {
		t.Setenv("DATABASE_URL", "postgres://example")
		t.Setenv("LOCAL_SINGLE_USER_MODE", "true")

		cfg, err := config.Load()
		require.NoError(t, err)
		require.NotNil(t, cfg)
		assert.True(t, cfg.LocalSingleUserMode)
	})
}

func TestLocalSingleUserModeRejectedWithPublicDemo(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("LOCAL_SINGLE_USER_MODE", "true")
	t.Setenv("PUBLIC_DEMO_ENABLED", "true")
	t.Setenv("PUBLIC_DEMO_PROJECT_ID", "11111111-1111-1111-1111-111111111111")

	cfg, err := config.Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "LOCAL_SINGLE_USER_MODE")
	assert.Contains(t, err.Error(), "PUBLIC_DEMO_ENABLED")
}

func TestLoad_RejectsPublicDemoWithoutProjectID(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_DEMO_ENABLED", "true")

	cfg, err := config.Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "PUBLIC_DEMO_PROJECT_ID")
}

func TestLoad_RejectsInvalidPublicDemoProjectID(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_DEMO_ENABLED", "true")
	t.Setenv("PUBLIC_DEMO_PROJECT_ID", "not-a-uuid")

	cfg, err := config.Load()
	require.Error(t, err)
	assert.Nil(t, cfg)
	assert.Contains(t, err.Error(), "PUBLIC_DEMO_PROJECT_ID")
}

func TestLoad_DefaultsPublicDemoLabel(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://example")
	t.Setenv("PUBLIC_DEMO_ENABLED", "true")
	t.Setenv("PUBLIC_DEMO_PROJECT_ID", "11111111-1111-1111-1111-111111111111")

	cfg, err := config.Load()
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.True(t, cfg.PublicDemo.Enabled)
	assert.Equal(t, "11111111-1111-1111-1111-111111111111", cfg.PublicDemo.ProjectID.String())
	assert.Equal(t, "Sample data", cfg.PublicDemo.Label)
}
