package api

import (
	"sync"
	"time"

	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/ai"
	"github.com/continua-ai/continua/internal/ai/agent"
	"github.com/continua-ai/continua/internal/ai/semantic"
	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/coding"
	"github.com/continua-ai/continua/internal/coding/helper"
	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/engine/journal"
	"github.com/continua-ai/continua/internal/engine/supervisor"
	"github.com/continua-ai/continua/internal/enginecontrol"
	"github.com/continua-ai/continua/internal/ingest"
	"github.com/continua-ai/continua/internal/store"
)

// MaxBodySize is the maximum request body size (5MB).
const MaxBodySize = 5 * 1024 * 1024

const (
	defaultPageLimit = int32(50)
	maxPageLimit     = int32(200)
	// The search endpoints are tools too: a small page keeps a result within a model's
	// result budget.
	defaultSearchLimit = int32(20)
	maxSearchLimit     = int32(100)
)

// Server implements the ServerInterface for the Continua API.
type Server struct {
	store               store.Store
	ingestService       *ingest.Service
	engineControl       *engineControlService
	engineSharedControl *enginecontrol.Service
	engineSchema        *engineSchema
	// engine runs engine v2. It is nil on a server that stores its data in Postgres.
	engine *supervisor.Supervisor
	// mcpServersFile has the upstreams of the MCP front of engine v2 (#585), and mcpFront
	// is the front.
	mcpServersFile string
	mcpFront       mcpFront
	// journal is what NewReadServer got.
	journal *journal.Store
	// attachHeartbeat is how often an attach stream writes a newline.
	attachHeartbeat time.Duration
	// allowedHosts are the hosts, beyond loopback, that a request may name in its
	// Host or Origin header: the bind host plus CONTINUA_ALLOWED_HOSTS.
	allowedHosts []string
	// authToken is CONTINUA_AUTH_TOKEN: when set, every request but the health
	// probe must send it as a bearer token.
	authToken string
	// version is the build version that GET /api/health reports.
	version BuildVersion
	// aiService builds the AI service on the first /api/ai request, so nothing AI
	// runs at start. It is nil when the /api/ai routes and /v1/mcp are off
	// (config.AIConfig).
	aiService func() *ai.Service
	// aiRunner builds the runner of the AI runs on first use. It is nil with aiService.
	aiRunner func() *agent.Runner
	// semanticIndex builds the index of the semantic search on first use. It is nil with
	// aiService, and on a store without vectors.
	semanticIndex func() *semantic.Index
	// coding is the coding agents section. It is nil on a server that stores its data in
	// Postgres, and in a process that only reads the store.
	coding *coding.Service
	// helpers let the user's own agent work for them. It is nil without coding, and with CONTINUA_AI_DISABLED.
	helpers *codingHelpers
	// aiPing is how often an AI event stream sends a comment line.
	aiPing time.Duration
}

// BuildVersion is the version that the build sets in cmd/continua, which
// `continua version` prints.
type BuildVersion string

// NewServer creates a new API server with the given dependencies.
func NewServer(s store.Store, ingestService *ingest.Service) *Server {
	// NewServer's callers apply every migration up front.
	schema := newEngineSchema(nil)
	schema.ready.Store(true)
	return &Server{
		store:           s,
		ingestService:   ingestService,
		engineSchema:    schema,
		attachHeartbeat: 10 * time.Second,
		aiPing:          15 * time.Second,
	}
}

// NewReadServer creates the server of a process that only reads the store, such as
// `continua mcp serve`. It has no engine, and reads the engine v2 runs from j, which is nil
// when the store is Postgres. It cannot migrate older engine tables, so reads of them fail.
func NewReadServer(s store.Store, j *journal.Store) *Server {
	server := NewServer(s, nil)
	server.journal = j
	return server
}

// serverParams are what the server that cmd/continua wires takes. The engine
// control plane comes only with Postgres (DATABASE_URL); without it every
// /v1/engine request answers 501 engine_unavailable. Engine v2 comes only with
// SQLite; without it its endpoints answer the same.
type serverParams struct {
	fx.In

	Lifecycle     fx.Lifecycle
	Store         store.Store
	Ingest        *ingest.Service
	Config        *config.Config
	Version       BuildVersion
	Engine        *supervisor.Supervisor `optional:"true"`
	EngineControl *engineControlService  `optional:"true"`
	EngineShared  *enginecontrol.Service `optional:"true"`
	Coding        *coding.Service        `optional:"true"`
}

func newConfiguredServer(p serverParams) *Server { //nolint:gocritic // fx passes its parameters by value
	server := NewServer(p.Store, p.Ingest)
	server.allowedHosts = append([]string{p.Config.Server.Host}, p.Config.Server.AllowedHosts...)
	server.authToken = p.Config.Server.AuthToken
	server.version = p.Version
	server.engine = p.Engine
	server.coding = p.Coding
	if p.Coding != nil && !p.Config.AI.Disabled && helper.IsSupported {
		server.useHelpers(p.Config.AI.CredentialsFile)
		p.Lifecycle.Append(fx.StopHook(server.helpers.repairs.Close))
	}
	server.mcpServersFile = p.Config.Database.MCPServersFile()
	if p.Config.AI.Enabled {
		server.aiService = sync.OnceValue(func() *ai.Service { return ai.NewService(p.Store, &p.Config.AI) })
		server.aiRunner = sync.OnceValue(func() *agent.Runner {
			router := NewInProcessRouter(server, middleware.NewLocalProjectResolver(p.Store))
			return agent.NewRunner(p.Store, server.aiService(), router, p.Ingest)
		})
		if vectors, ok := p.Store.(store.VecStore); ok {
			server.semanticIndex = sync.OnceValue(func() *semantic.Index { return semantic.New(vectors, server.aiService()) })
		}
	}
	if p.EngineControl != nil {
		p.EngineControl.completionGrace = p.Config.Engine.LeaseCompletionGrace
		server.engineControl = p.EngineControl
		server.engineSharedControl = p.EngineShared
		server.engineSchema = newEngineSchema(p.EngineControl.migrateSchema)
	}
	return server
}
