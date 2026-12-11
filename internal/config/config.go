package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Config holds the application configuration.
// For Phase 2, configuration is loaded from environment variables only.
type Config struct {
	Server     ServerConfig
	Database   DatabaseConfig
	Ingest     IngestConfig
	Engine     EngineConfig
	Jobs       JobsConfig
	PublicDemo PublicDemoConfig

	// LocalSingleUserMode opts the deployment into API-key-free, loopback-only
	// debugger access. Sourced from LOCAL_SINGLE_USER_MODE; defaults to false.
	LocalSingleUserMode bool
}

// ServerConfig holds HTTP server configuration.
type ServerConfig struct {
	Host string
	Port string
	// AllowedHosts are the host names, beyond loopback and Host, that requests may
	// address in their Host or Origin header. Sourced from CONTINUA_ALLOWED_HOSTS,
	// a comma-separated list.
	AllowedHosts []string
}

// DatabaseConfig holds database connection configuration.
type DatabaseConfig struct {
	URL string
}

// IngestConfig holds async ingest configuration.
type IngestConfig struct {
	TrueAsyncDefault       bool
	DependencyRetryWindow  time.Duration
	FailedPayloadRetention time.Duration

	// OTLPEnabled gates the preview OTLP/HTTP trace ingestion endpoint. Sourced from
	// INGEST_OTLP_ENABLED; defaults to false, which makes POST /v1/traces 404.
	OTLPEnabled bool
}

// JobsConfig holds River queue worker configuration.
//
// A River queue fetches at most MaxWorkers jobs per fetch and fetches at most
// once per FetchCooldown, so its throughput ceiling is
// workers / FetchCooldown even when each job takes a few milliseconds.
type JobsConfig struct {
	IngestWorkers      int
	MaintenanceWorkers int
	DefaultWorkers     int
	FetchCooldown      time.Duration
}

// DefaultRiverFetchCooldown is the RIVER_FETCH_COOLDOWN default. River's own
// 100ms default caps a 4-worker queue at 40 jobs/s. Ingest jobs take ~4ms, so at
// 2ms job cost and database capacity set the drain rate. An idle queue still
// fetches only on insert notification or the 1s poll.
const DefaultRiverFetchCooldown = 2 * time.Millisecond

// EngineConfig holds public engine API rollout settings.
type EngineConfig struct {
	PublicAPIEnabled         bool
	ProjectionRetentionAfter time.Duration
	HistoryRetentionAfter    time.Duration
	LeaseCompletionGrace     time.Duration
}

// RetentionEnabled reports whether the engine retention job runs.
func (c EngineConfig) RetentionEnabled() bool {
	return c.ProjectionRetentionAfter > 0 || c.HistoryRetentionAfter > 0
}

// PublicDemoConfig controls the hosted public portfolio demo mode.
type PublicDemoConfig struct {
	Enabled   bool
	ProjectID uuid.UUID
	Label     string
}

// Address returns the server address in host:port format.
func (s ServerConfig) Address() string {
	return s.Host + ":" + s.Port
}

// LogLevel reads LOG_LEVEL: debug, info, warn or error. The default is info.
// serve applies it before Fx starts, so LOG_LEVEL=debug also shows the Fx events.
func LogLevel() (slog.Level, error) {
	level := slog.LevelInfo
	value := strings.TrimSpace(os.Getenv("LOG_LEVEL"))
	if value == "" {
		return level, nil
	}
	if err := level.UnmarshalText([]byte(value)); err != nil {
		return 0, fmt.Errorf("LOG_LEVEL must be one of debug, info, warn, error: %w", err)
	}
	return level, nil
}

// Load loads configuration from environment variables.
// Required: DATABASE_URL
// Optional: HOST (default: 127.0.0.1), PORT (default: 8080), CONTINUA_ALLOWED_HOSTS
func Load() (*Config, error) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		return nil, errors.New("DATABASE_URL environment variable is required")
	}

	host := os.Getenv("HOST")
	if host == "" {
		host = "127.0.0.1"
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	allowedHosts, err := loadAllowedHosts()
	if err != nil {
		return nil, err
	}

	trueAsyncDefault, err := loadBool("INGEST_TRUE_ASYNC_DEFAULT")
	if err != nil {
		return nil, err
	}
	otlpEnabled, err := loadBool("INGEST_OTLP_ENABLED")
	if err != nil {
		return nil, err
	}
	engineConfig, err := loadEngineConfig()
	if err != nil {
		return nil, err
	}
	dependencyRetryWindow, err := loadDuration("INGEST_DEPENDENCY_RETRY_WINDOW", 15*time.Minute)
	if err != nil {
		return nil, err
	}
	failedPayloadRetention, err := loadDuration("INGEST_FAILED_PAYLOAD_RETENTION", 7*24*time.Hour)
	if err != nil {
		return nil, err
	}
	jobsConfig, err := loadJobsConfig()
	if err != nil {
		return nil, err
	}
	publicDemoConfig, err := loadPublicDemoConfig()
	if err != nil {
		return nil, err
	}
	localSingleUserMode, err := loadBool("LOCAL_SINGLE_USER_MODE")
	if err != nil {
		return nil, err
	}
	// Fail closed: an unauthenticated loopback bypass must never coexist with a
	// multi-identity auth posture. Refuse to boot rather than silently picking one.
	if localSingleUserMode && publicDemoConfig.Enabled {
		return nil, errors.New("LOCAL_SINGLE_USER_MODE cannot be enabled together with PUBLIC_DEMO_ENABLED")
	}

	return &Config{
		Server: ServerConfig{
			Host:         host,
			Port:         port,
			AllowedHosts: allowedHosts,
		},
		Database: DatabaseConfig{
			URL: dbURL,
		},
		Ingest: IngestConfig{
			TrueAsyncDefault:       trueAsyncDefault,
			DependencyRetryWindow:  dependencyRetryWindow,
			FailedPayloadRetention: failedPayloadRetention,
			OTLPEnabled:            otlpEnabled,
		},
		Engine:              engineConfig,
		Jobs:                jobsConfig,
		PublicDemo:          publicDemoConfig,
		LocalSingleUserMode: localSingleUserMode,
	}, nil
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

// loadEngineConfig reads the engine rollout settings. Retention windows are
// validated as a pair because a history window without a projection window
// would purge history the projector still needs.
func loadEngineConfig() (EngineConfig, error) {
	publicAPIEnabled, err := loadBool("ENGINE_PUBLIC_API_ENABLED")
	if err != nil {
		return EngineConfig{}, err
	}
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
		PublicAPIEnabled:         publicAPIEnabled,
		ProjectionRetentionAfter: projectionRetentionAfter,
		HistoryRetentionAfter:    historyRetentionAfter,
		LeaseCompletionGrace:     leaseCompletionGrace,
	}, nil
}

func loadJobsConfig() (JobsConfig, error) {
	ingestWorkers, err := loadInt("RIVER_QUEUE_INGEST_WORKERS", 4)
	if err != nil {
		return JobsConfig{}, err
	}
	maintenanceWorkers, err := loadInt("RIVER_QUEUE_MAINTENANCE_WORKERS", 1)
	if err != nil {
		return JobsConfig{}, err
	}
	defaultWorkers, err := loadInt("RIVER_QUEUE_DEFAULT_WORKERS", 1)
	if err != nil {
		return JobsConfig{}, err
	}
	fetchCooldown, err := loadDuration("RIVER_FETCH_COOLDOWN", DefaultRiverFetchCooldown)
	if err != nil {
		return JobsConfig{}, err
	}
	// River rejects a cooldown below 1ms or above its fetch poll interval,
	// which the client leaves at the 1s default.
	if fetchCooldown < time.Millisecond || fetchCooldown > time.Second {
		return JobsConfig{}, fmt.Errorf("RIVER_FETCH_COOLDOWN must be between 1ms and 1s, got %s", fetchCooldown)
	}

	return JobsConfig{
		IngestWorkers:      ingestWorkers,
		MaintenanceWorkers: maintenanceWorkers,
		DefaultWorkers:     defaultWorkers,
		FetchCooldown:      fetchCooldown,
	}, nil
}

func loadPublicDemoConfig() (PublicDemoConfig, error) {
	enabled, err := loadBool("PUBLIC_DEMO_ENABLED")
	if err != nil {
		return PublicDemoConfig{}, err
	}

	if !enabled {
		return PublicDemoConfig{}, nil
	}

	rawProjectID := strings.TrimSpace(os.Getenv("PUBLIC_DEMO_PROJECT_ID"))
	if rawProjectID == "" {
		return PublicDemoConfig{}, errors.New("PUBLIC_DEMO_PROJECT_ID is required when PUBLIC_DEMO_ENABLED is true")
	}

	projectID, err := uuid.Parse(rawProjectID)
	if err != nil {
		return PublicDemoConfig{}, fmt.Errorf("PUBLIC_DEMO_PROJECT_ID must be a valid UUID: %w", err)
	}

	label := strings.TrimSpace(os.Getenv("PUBLIC_DEMO_LABEL"))
	if label == "" {
		label = "Sample data"
	}

	return PublicDemoConfig{
		Enabled:   true,
		ProjectID: projectID,
		Label:     label,
	}, nil
}

// loadBool reads an opt-in boolean environment variable. Every boolean setting
// defaults to off, so an unset variable is false.
func loadBool(key string) (bool, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return false, nil
	}

	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be a valid boolean: %w", key, err)
	}
	return value, nil
}

func loadInt(key string, defaultValue int) (int, error) {
	raw := os.Getenv(key)
	if raw == "" {
		return defaultValue, nil
	}

	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a valid integer: %w", key, err)
	}
	if value < 0 {
		return 0, fmt.Errorf("%s must be non-negative", key)
	}
	return value, nil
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
