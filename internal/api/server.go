package api

import (
	"context"

	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/store"
)

// MaxBodySize is the maximum request body size (5MB).
const MaxBodySize = 5 * 1024 * 1024

const (
	defaultPageLimit = int32(50)
	maxPageLimit     = int32(200)
)

// Server implements the ServerInterface for the Continua API.
type Server struct {
	store                  *store.Store
	ingestService          *ingest.Service
	engineControl          *engineControlService
	engineSharedControl    *enginecontrol.Service
	engineSchema           *engineSchema
	enginePublicAPIEnabled bool
	// otlpIngestEnabled gates the preview OTLP/HTTP trace ingestion surface the same way
	// enginePublicAPIEnabled gates /v1/engine: the route 404s while the flag is off.
	otlpIngestEnabled   bool
	publicDemoConfig    config.PublicDemoConfig
	localSingleUserMode bool
	// allowedHosts are the hosts, beyond loopback, that a request may name in its
	// Host or Origin header: the bind host plus CONTINUA_ALLOWED_HOSTS.
	allowedHosts []string
}

// NewServer creates a new API server with the given dependencies.
func NewServer(s *store.Store, ingestService *ingest.Service) *Server {
	// NewServer's callers apply every migration up front.
	schema := newEngineSchema(nil)
	schema.ready.Store(true)
	return &Server{
		store:         s,
		ingestService: ingestService,
		engineSchema:  schema,
	}
}

func newConfiguredServer(
	s *store.Store,
	ingestService *ingest.Service,
	shared *enginecontrol.Service,
	cfg *config.Config,
) *Server {
	server := NewServer(s, ingestService)
	server.engineControl = newEngineControlService(s)
	server.engineSharedControl = shared
	// Migrate the database the store talks to.
	server.engineSchema = newEngineSchema(func(ctx context.Context) error {
		return store.MigrateEngine(ctx, s.Pool().Config().ConnString())
	})
	if cfg != nil {
		server.enginePublicAPIEnabled = cfg.Engine.PublicAPIEnabled
		server.otlpIngestEnabled = cfg.Ingest.OTLPEnabled
		server.engineControl.completionGrace = cfg.Engine.LeaseCompletionGrace
		server.publicDemoConfig = cfg.PublicDemo
		server.localSingleUserMode = cfg.LocalSingleUserMode
		server.allowedHosts = append([]string{cfg.Server.Host}, cfg.Server.AllowedHosts...)
	}
	return server
}
