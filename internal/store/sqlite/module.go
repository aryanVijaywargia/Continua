package sqlite

import (
	"context"

	"go.uber.org/fx"

	"github.com/aryanvijaywargia/continua/internal/config"
	"github.com/aryanvijaywargia/continua/internal/store"
)

// Module provides the SQLite store at the configured path, as a store.Store and, for the
// engine journal, as a *Store. Open creates the file and applies the migrations, so
// nothing that uses the store is built before the schema is current. The store closes
// when the app stops.
var Module = fx.Module("store", fx.Provide(newStore, func(s *Store) store.Store { return s }))

func newStore(lc fx.Lifecycle, cfg *config.Config) (*Store, error) {
	s, err := Open(context.Background(), cfg.Database.Path)
	if err != nil {
		return nil, err
	}
	lc.Append(fx.StopHook(s.Close))
	return s, nil
}
