package api

import (
	"log/slog"
	"net/http"
	"os"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/aryanvijaywargia/continua/internal/api/middleware"
	"github.com/aryanvijaywargia/continua/internal/engine/shim"
	"github.com/aryanvijaywargia/continua/internal/engine/upstreams"
)

// The routes of the Streamable HTTP front of engine v2 (#585), which is not REST and not in
// OpenAPI. /v1/mcp is the MCP server of Continua itself, for its traces.
const (
	mcpFrontPath      = "/mcp/{server}"
	mcpFrontKeyedPath = "/mcp/r/{run_key}/{server}"
)

// mcpFront holds the front, which the first request to it starts.
type mcpFront struct {
	mu      sync.Mutex
	front   *shim.Front
	stopped bool
}

// serveMCPFront answers a request to the front, for the project of the request.
func (s *Server) serveMCPFront(resolver middleware.ProjectResolver) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.engineV2(w); !ok {
			return
		}
		projectID, ok := requestProjectID(w, r)
		if !ok {
			return
		}
		project, err := s.store.GetProject(r.Context(), projectID)
		if err != nil {
			slog.ErrorContext(r.Context(), "read the project of an MCP request", "err", err)
			writeError(w, http.StatusInternalServerError, "internal_error", "Failed to read the project")
			return
		}
		front := s.startMCPFront(resolver)
		if front == nil {
			writeError(w, http.StatusServiceUnavailable, "stopping", "Continua is stopping.")
			return
		}
		front.Serve(w, r, shim.Route{
			Project: project.Name, Server: chi.URLParam(r, "server"), RunKey: chi.URLParam(r, "run_key"),
		})
	}
}

// startMCPFront returns the front, and starts it on the first call. It returns nil after
// StopMCPFront.
func (s *Server) startMCPFront(resolver middleware.ProjectResolver) *shim.Front {
	s.mcpFront.mu.Lock()
	defer s.mcpFront.mu.Unlock()
	if s.mcpFront.stopped {
		return nil
	}
	if s.mcpFront.front == nil {
		s.mcpFront.front = shim.NewFront(shim.FrontOptions{
			API:      NewInProcessRouter(s, resolver),
			Upstream: s.mcpUpstream,
		})
	}
	return s.mcpFront.front
}

// StopMCPFront ends the sessions of the front, before the engine stops: the ends of their
// calls go to the journal.
func (s *Server) StopMCPFront() {
	s.mcpFront.mu.Lock()
	front := s.mcpFront.front
	s.mcpFront.stopped = true
	s.mcpFront.mu.Unlock()
	if front != nil {
		front.Close()
	}
}

// mcpUpstream returns the registered MCP server with this name. The variables of its
// headers come from the environment of the server.
func (s *Server) mcpUpstream(name string) (*shim.Upstream, bool, error) {
	server, found, err := upstreams.New(s.mcpServersFile).Get(name)
	if err != nil || !found {
		return nil, found, err
	}
	address, header, err := server.Resolve(os.LookupEnv)
	if err != nil {
		return nil, false, err
	}
	return &shim.Upstream{URL: address, Header: header}, true, nil
}
