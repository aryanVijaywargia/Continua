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
)

// DefaultPort is the server's port when PORT is not set.
const DefaultPort = 8080

// Config holds the application configuration, loaded from environment variables only.
type Config struct {
	Server   ServerConfig
	Database DatabaseConfig
	Engine   EngineConfig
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
	// URL is DATABASE_URL: the platform uses Postgres there. The engine needs it until
	// it moves to SQLite (#462).
	URL string
	// Path is the SQLite file $CONTINUA_HOME/continua.db, used when DATABASE_URL is
	// not set. The default home is ~/.continua.
	Path string
}

// EngineConfig holds the engine retention and lease settings.
type EngineConfig struct {
	ProjectionRetentionAfter time.Duration
	HistoryRetentionAfter    time.Duration
	LeaseCompletionGrace     time.Duration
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
// CONTINUA_AUTH_TOKEN, and the engine settings.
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
	if cfg.Server.AuthToken == "" && !isLoopbackHost(cfg.Server.Host) {
		return nil, fmt.Errorf("HOST=%s is not a loopback address: set CONTINUA_AUTH_TOKEN to require "+
			"`Authorization: Bearer <token>` on every request, or bind HOST=127.0.0.1", cfg.Server.Host)
	}
	return cfg, nil
}

// isLoopbackHost reports whether a HOST value binds only the loopback
// interface. A wildcard address or any other host name is not loopback.
func isLoopbackHost(host string) bool {
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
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
