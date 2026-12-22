package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/continua-ai/continua/internal/ai/llm"
)

// DefaultPort is the server's port when PORT is not set.
const DefaultPort = 8080

// defaultEngineStartGrace is EngineConfig.StartGrace when ENGINE_START_GRACE is not set.
const defaultEngineStartGrace = 3 * time.Second

// Config holds the application configuration, loaded from environment variables only.
type Config struct {
	Server   ServerConfig
	Database DatabaseConfig
	Engine   EngineConfig
	AI       AIConfig
}

// ServerConfig holds HTTP server configuration.
type ServerConfig struct {
	Host string
	Port string
	// PortSet reports that PORT was set. On DefaultPort the server takes the next free
	// port when DefaultPort is in use; on a port that PORT names it fails instead.
	PortSet bool
	// AllowedHosts are the host names, beyond loopback and Host, that requests may
	// address in their Host or Origin header. Sourced from CONTINUA_ALLOWED_HOSTS,
	// a comma-separated list.
	AllowedHosts []string
	// AuthToken is the bearer token every request must send, from
	// CONTINUA_AUTH_TOKEN. Empty means no request needs a credential, which Load
	// allows only on a loopback bind.
	AuthToken string
}

// DatabaseConfig names the platform database. Exactly one field is set.
type DatabaseConfig struct {
	// URL is DATABASE_URL: the platform uses Postgres there. Go workflows need it.
	URL string
	// Path is the SQLite file $CONTINUA_HOME/continua.db, used when DATABASE_URL is
	// not set. The default home is ~/.continua.
	Path string
}

// EngineConfig holds the engine settings. Retention and the lease grace belong to the
// engine on Postgres, the start grace to engine v2 (#578).
type EngineConfig struct {
	ProjectionRetentionAfter time.Duration
	HistoryRetentionAfter    time.Duration
	LeaseCompletionGrace     time.Duration
	// StartGrace is how long after the engine starts an executor has to attach again
	// before its running write steps become in_doubt, from ENGINE_START_GRACE.
	StartGrace time.Duration
}

// AIConfig holds the AI settings that the environment sets. A value set here wins over
// the one that Settings stores. The API keys stay out of it: internal/ai reads them when
// it needs them.
type AIConfig struct {
	// Enabled reports that the /api/ai routes, /v1/mcp and `continua mcp serve` exist:
	// CONTINUA_AI_PREVIEW is true and CONTINUA_AI_DISABLED is not (#625 removes the
	// preview flag).
	Enabled bool
	// Disabled is CONTINUA_AI_DISABLED. It also stops the tools about coding agents, which are no
	// part of the preview.
	Disabled bool
	// Provider, BaseURL, Model and FastModel come from CONTINUA_AI_PROVIDER,
	// CONTINUA_AI_BASE_URL, CONTINUA_AI_MODEL and CONTINUA_AI_FAST_MODEL.
	Provider  string
	BaseURL   string
	Model     string
	FastModel string
	// CredentialsFile is $CONTINUA_HOME/credentials.json, which holds the API keys on
	// a machine without an OS keychain, and else the names of those in the keychain. It is
	// set only when Enabled is.
	CredentialsFile string
}

// MCPServersFile is $CONTINUA_HOME/mcp-servers.json, which has the MCP servers of the HTTP
// front of engine v2 (`continua mcp add`). It is "" when the data is in Postgres, where
// engine v2 does not run.
func (d DatabaseConfig) MCPServersFile() string {
	if d.Path == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(d.Path), "mcp-servers.json")
}

// CodingFile is $CONTINUA_HOME/coding.db, which has what the coding agents section read of
// the session histories (internal/coding). It is "" when the data is in Postgres, where the
// section does not run.
func (d DatabaseConfig) CodingFile() string {
	if d.Path == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(d.Path), "coding.db")
}

// RetentionEnabled reports whether the maintenance timer runs engine retention.
func (c EngineConfig) RetentionEnabled() bool {
	return c.ProjectionRetentionAfter > 0 || c.HistoryRetentionAfter > 0
}

// Address returns the server address in host:port format.
func (s *ServerConfig) Address() string {
	return s.Host + ":" + s.Port
}

// LogLevel reads LOG_LEVEL: debug, info, warn or error. An unset LOG_LEVEL gives
// fallback. serve applies it before Fx starts, so LOG_LEVEL=debug also shows the Fx
// events.
func LogLevel(fallback slog.Level) (slog.Level, error) {
	level := fallback
	value := strings.TrimSpace(os.Getenv("LOG_LEVEL"))
	if value == "" {
		return level, nil
	}
	if err := level.UnmarshalText([]byte(value)); err != nil {
		return 0, fmt.Errorf("LOG_LEVEL must be one of debug, info, warn, error: %w", err)
	}
	return level, nil
}

// Load loads configuration from environment variables, all optional: DATABASE_URL
// (unset: SQLite at $CONTINUA_HOME/continua.db), CONTINUA_HOME (default ~/.continua),
// HOST (default 127.0.0.1), PORT (default 8080), CONTINUA_ALLOWED_HOSTS,
// CONTINUA_AUTH_TOKEN, the engine settings, and the AI settings (loadAIConfig).
//
// Load does not check the bind, so commands that serve no requests, such as
// migrate and demo, run with any HOST. The server loads with LoadServer.
func Load() (*Config, error) {
	database := DatabaseConfig{URL: os.Getenv("DATABASE_URL")}
	if database.URL == "" {
		home, err := continuaHome()
		if err != nil {
			return nil, err
		}
		database.Path = filepath.Join(home, "continua.db")
	}

	host := os.Getenv("HOST")
	if host == "" {
		host = "127.0.0.1"
	}

	port := os.Getenv("PORT")
	portSet := port != ""
	if !portSet {
		port = strconv.Itoa(DefaultPort)
	}

	allowedHosts, err := loadAllowedHosts()
	if err != nil {
		return nil, err
	}

	authToken := strings.TrimSpace(os.Getenv("CONTINUA_AUTH_TOKEN"))

	engineConfig, err := loadEngineConfig()
	if err != nil {
		return nil, err
	}

	aiConfig, err := loadAIConfig()
	if err != nil {
		return nil, err
	}

	return &Config{
		Server: ServerConfig{
			Host:         host,
			Port:         port,
			PortSet:      portSet,
			AllowedHosts: allowedHosts,
			AuthToken:    authToken,
		},
		Database: database,
		Engine:   engineConfig,
		AI:       aiConfig,
	}, nil
}

// continuaHome returns CONTINUA_HOME as an absolute path, or ~/.continua when it is
// not set.
func continuaHome() (string, error) {
	if home := os.Getenv("CONTINUA_HOME"); home != "" {
		abs, err := filepath.Abs(home)
		if err != nil {
			return "", fmt.Errorf("CONTINUA_HOME: %w", err)
		}
		return abs, nil
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("set CONTINUA_HOME or DATABASE_URL: %w", err)
	}
	return filepath.Join(userHome, ".continua"), nil
}

// LoadServer loads the configuration of the process that serves requests. A server
// reachable from other machines must not be open, so a HOST that is not a loopback
// address needs CONTINUA_AUTH_TOKEN, and every request must then carry the token.
func LoadServer() (*Config, error) {
	cfg, err := Load()
	if err != nil {
		return nil, err
	}
	if cfg.Server.AuthToken == "" && !IsLoopbackHost(cfg.Server.Host) {
		return nil, fmt.Errorf("HOST=%s is not a loopback address: set CONTINUA_AUTH_TOKEN to require "+
			"`Authorization: Bearer <token>` on every request, or bind HOST=127.0.0.1", cfg.Server.Host)
	}
	return cfg, nil
}

// IsLoopbackHost reports whether a host names only the loopback interface: localhost
// or a loopback address. A wildcard address or any other host name is not loopback. The
// length check leaves out localhoſt, which strings.EqualFold takes for localhost.
func IsLoopbackHost(host string) bool {
	host = strings.Trim(host, "[]")
	if len(host) == len("localhost") && strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// loadAllowedHosts reads CONTINUA_ALLOWED_HOSTS. An entry is a host name, with
// an optional port; a URL is rejected because its scheme would never match.
func loadAllowedHosts() ([]string, error) {
	var hosts []string
	for _, entry := range strings.Split(os.Getenv("CONTINUA_ALLOWED_HOSTS"), ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			return nil, fmt.Errorf("CONTINUA_ALLOWED_HOSTS entries must be host names, not URLs: %q", entry)
		}
		hosts = append(hosts, entry)
	}
	return hosts, nil
}

// loadAIConfig reads the AI settings. With the routes off it reads nothing else, so a
// bad AI value cannot stop a server that does not use AI.
func loadAIConfig() (AIConfig, error) {
	preview, err := loadBool("CONTINUA_AI_PREVIEW")
	if err != nil {
		return AIConfig{}, err
	}
	disabled, err := loadBool("CONTINUA_AI_DISABLED")
	if err != nil {
		return AIConfig{}, err
	}
	if !preview || disabled {
		return AIConfig{Disabled: disabled}, nil
	}

	cfg := AIConfig{
		Enabled:   true,
		Provider:  strings.TrimSpace(os.Getenv("CONTINUA_AI_PROVIDER")),
		BaseURL:   strings.TrimSpace(os.Getenv("CONTINUA_AI_BASE_URL")),
		Model:     strings.TrimSpace(os.Getenv("CONTINUA_AI_MODEL")),
		FastModel: strings.TrimSpace(os.Getenv("CONTINUA_AI_FAST_MODEL")),
	}
	if cfg.Provider != "" {
		if _, err := llm.LookupSpec(cfg.Provider); err != nil {
			return AIConfig{}, fmt.Errorf("CONTINUA_AI_PROVIDER: %w", err)
		}
	}
	if cfg.BaseURL != "" {
		if _, err := llm.ParseBaseURL(cfg.BaseURL); err != nil {
			return AIConfig{}, fmt.Errorf("CONTINUA_AI_BASE_URL: %w", err)
		}
	}
	home, err := continuaHome()
	if err != nil {
		return AIConfig{}, err
	}
	cfg.CredentialsFile = filepath.Join(home, "credentials.json")
	return cfg, nil
}

func loadBool(key string) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return false, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be 1 or 0: %w", key, err)
	}
	return value, nil
}

// loadEngineConfig reads the engine settings. Retention windows are
// validated as a pair because a history window without a projection window
// would purge history the projector still needs.
func loadEngineConfig() (EngineConfig, error) {
	projectionRetentionAfter, err := loadOptionalDuration("ENGINE_PROJECTION_RETENTION_AFTER")
	if err != nil {
		return EngineConfig{}, err
	}
	historyRetentionAfter, err := loadOptionalDuration("ENGINE_HISTORY_RETENTION_AFTER")
	if err != nil {
		return EngineConfig{}, err
	}
	leaseCompletionGrace, err := loadDuration("ENGINE_LEASE_COMPLETION_GRACE", 0)
	if err != nil {
		return EngineConfig{}, err
	}
	startGrace, err := loadDuration("ENGINE_START_GRACE", defaultEngineStartGrace)
	if err != nil {
		return EngineConfig{}, err
	}
	if historyRetentionAfter > 0 && projectionRetentionAfter <= 0 {
		return EngineConfig{}, errors.New("ENGINE_HISTORY_RETENTION_AFTER requires ENGINE_PROJECTION_RETENTION_AFTER to be set and greater than zero")
	}
	if historyRetentionAfter > 0 && historyRetentionAfter <= projectionRetentionAfter {
		return EngineConfig{}, errors.New("ENGINE_HISTORY_RETENTION_AFTER must be greater than ENGINE_PROJECTION_RETENTION_AFTER")
	}

	return EngineConfig{
		ProjectionRetentionAfter: projectionRetentionAfter,
		HistoryRetentionAfter:    historyRetentionAfter,
		LeaseCompletionGrace:     leaseCompletionGrace,
		StartGrace:               startGrace,
	}, nil
}

func loadDuration(key string, defaultValue time.Duration) (time.Duration, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return defaultValue, nil
	}

	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a valid duration: %w", key, err)
	}
	if value < 0 {
		return 0, errors.New(key + " must be non-negative")
	}
	return value, nil
}

func loadOptionalDuration(key string) (time.Duration, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return 0, nil
	}

	value, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a valid duration: %w", key, err)
	}
	if value < 0 {
		return 0, errors.New(key + " must be non-negative")
	}
	if value == 0 {
		return 0, nil
	}
	return value, nil
}
