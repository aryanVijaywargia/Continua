package sqlite

import (
	"context"

	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store"
)

// Module provides the SQLite store at the configured path as a store.Store. Open
// creates the file and applies the migrations, so nothing that uses the store is built
// before the schema is current. The store closes when the app stops.
var Module = fx.Module("store",
	fx.Provide(newStore),
	// The engine journal prototype (#579) needs the concrete store.
	fx.Provide(func(s *Store) store.Store { return s }),
)

func newStore(lc fx.Lifecycle, cfg *config.Config) (*Store, error) {
	s, err := Open(context.Background(), cfg.Database.Path)
	if err != nil {
		return nil, err
	}
	lc.Append(fx.StopHook(s.Close))
	return s, nil
}
