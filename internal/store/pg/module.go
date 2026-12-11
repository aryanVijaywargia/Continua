package pg

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store"
)

// Module provides the Postgres store, as a store.Store for the platform and as a
// *Store for the engine control plane. It applies the migrations before it opens the
// pool, so nothing that uses the database is built before the schema is current.
var Module = fx.Module("store",
	fx.Provide(migrateSchema),
	fx.Provide(newPool),
	fx.Provide(fx.Annotate(New, fx.As(fx.Self()), fx.As(new(store.Store)))),
)

// migratedSchema marks that migrateSchema has run. newPool takes it.
type migratedSchema struct{}

// migrateSchema applies the platform migrations. The engine schema waits for
// the first /v1/engine request, unless engine retention is on: the maintenance
// timer reads the engine tables from its first run, at start.
func migrateSchema(cfg *config.Config) (migratedSchema, error) {
	ctx := context.Background()
	if err := MigratePlatform(ctx, cfg.Database.URL); err != nil {
		return migratedSchema{}, err
	}
	if cfg.Engine.RetentionEnabled() {
		if err := MigrateEngine(ctx, cfg.Database.URL); err != nil {
			return migratedSchema{}, err
		}
	}
	return migratedSchema{}, nil
}

// newPool creates a connection pool with lifecycle management.
func newPool(lc fx.Lifecycle, cfg *config.Config, _ migratedSchema) (*pgxpool.Pool, error) {
	pool, err := NewPool(context.Background(), cfg)
	if err != nil {
		return nil, err
	}

	lc.Append(fx.Hook{
		OnStop: func(ctx context.Context) error {
			pool.Close()
			return nil
		},
	})

	return pool, nil
}
