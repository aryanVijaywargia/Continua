package api

import (
	"context"
	"net/http"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/aryanvijaywargia/continua/internal/api/middleware"
	"github.com/aryanvijaywargia/continua/internal/mcpserver"
)

// mcpPath is the MCP endpoint for the traces. /mcp/{server} and /mcp/r/ are for engine v2,
// which fronts the MCP servers of an agent there (#585).
const mcpPath = "/v1/mcp"

// newMCPHandler serves the read-only tools over MCP, for the project of each request. It
// builds the MCP handler, and the router that the tools call, on the first request.
func newMCPHandler(server *Server, resolver middleware.ProjectResolver) http.HandlerFunc {
	handler := sync.OnceValue(func() http.Handler {
		router := NewInProcessRouter(server, resolver)
		return mcpserver.NewHandler(func(r *http.Request) (*mcp.Server, error) {
			projectID, _ := middleware.GetProjectID(r.Context())
			remote := r.Context().Value(remoteClientKey{})
			return mcpserver.New(&mcpserver.Options{
				Open: func(ctx context.Context) (mcpserver.Source, func() error, error) {
					redact, err := server.aiService().Redacts(ctx, projectID)
					// The context of a tool call is not the one of r.
					calls := http.HandlerFunc(func(w http.ResponseWriter, call *http.Request) {
						router.ServeHTTP(w, call.WithContext(context.WithValue(call.Context(), remoteClientKey{}, remote)))
					})
					source := mcpserver.Source{Router: calls, ProjectID: projectID, Redact: redact}
					return source, func() error { return nil }, err
				},
				ConsoleURL: requestOrigin(r),
				OneRequest: true,
				Version:    string(server.version),
			})
		})
	})
	return func(w http.ResponseWriter, r *http.Request) { handler().ServeHTTP(w, r) }
}

// requestOrigin returns the address that the client used for the server, such as
// http://localhost:8080. The Host guard checked the host. The server speaks no TLS, so
// only a proxy in front of it can say that the client used https.
func requestOrigin(r *http.Request) string {
	scheme := "http://"
	if r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https://"
	}
	return scheme + r.Host
}
