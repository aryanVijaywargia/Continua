package api

import (
	"context"
	"fmt"
	"net/http"

	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/api/middleware"
	"github.com/continua-ai/continua/internal/store"
)

// Module provides API handlers for the application.
var Module = fx.Module("api",
	fx.Provide(newConfiguredServer),
	fx.Provide(newProjectResolver),
	fx.Provide(newRouterWithMounts),
)

type routerParams struct {
	fx.In
	Server   *Server
	Resolver middleware.ProjectResolver
	Mounts   []RouteMount `group:"route_mounts"`
}

func newRouterWithMounts(p routerParams) http.Handler {
	return NewRouter(p.Server, p.Resolver, p.Mounts...)
}

// newProjectResolver creates the default project before the server takes its
// first request, so the project exists from the first start on.
func newProjectResolver(s store.Store) (middleware.ProjectResolver, error) {
	if _, err := s.GetOrCreateProjectByName(context.Background(), middleware.DefaultProjectName); err != nil {
		return nil, fmt.Errorf("create the %q project: %w", middleware.DefaultProjectName, err)
	}
	return middleware.NewLocalProjectResolver(s), nil
}
