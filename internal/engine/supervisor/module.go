package supervisor

import (
	"go.uber.org/fx"

	"github.com/aryanvijaywargia/continua/internal/config"
	"github.com/aryanvijaywargia/continua/internal/store/sqlite"
)

// Module provides the Supervisor on the SQLite store. It gives the engine up when the app
// stops, after the HTTP server and before the store.
var Module = fx.Module("engine", fx.Provide(newSupervisor))

func newSupervisor(lc fx.Lifecycle, db *sqlite.Store, cfg *config.Config) *Supervisor {
	s := New(db, cfg.Engine.StartGrace)
	lc.Append(fx.StopHook(s.Close))
	return s
}
