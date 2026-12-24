package pg

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/fx"

	"github.com/continua-ai/continua/internal/config"
	"github.com/continua-ai/continua/internal/store"
)

// Module provides the Postgres store as a store.Store. It applies the migrations before
// it opens the pool, so nothing that uses the database is built before the schema is
// current.
var Module = fx.Module("store",
	fx.Provide(migrateSchema),
	fx.Provide(newPool),
	fx.Provide(fx.Annotate(New, fx.As(new(store.Store)))),
)

// migratedSchema marks that migrateSchema has run. newPool takes it.
type migratedSchema struct{}

// migrateSchema applies the platform migrations.
func migrateSchema(cfg *config.Config) (migratedSchema, error) {
	return migratedSchema{}, MigratePlatform(context.Background(), cfg.Database.URL)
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
