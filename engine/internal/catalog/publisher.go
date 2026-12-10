package catalog

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	"github.com/continua-ai/continua/engine/internal/store"
	publicworkflow "github.com/continua-ai/continua/engine/pkg/workflow"
)

type definitionCatalogWriter interface {
	UpsertDefinitionCatalogEntry(context.Context, enginedb.UpsertDefinitionCatalogEntryParams) (enginedb.EngineDefinitionCatalog, error)
	TouchDefinitionCatalogEntry(context.Context, enginedb.TouchDefinitionCatalogEntryParams) (int64, error)
	ListDefinitionCatalog(context.Context) ([]enginedb.EngineDefinitionCatalog, error)
	DeleteDefinitionCatalogEntry(context.Context, enginedb.DeleteDefinitionCatalogEntryParams) (int64, error)
}

// PublishDefinitions upserts the registered definitions and deletes the catalog rows of
// the others. It writes the rows in (name, version) order, the order a heartbeat of
// Registry.List uses, so a publish and another runtime's heartbeat lock the rows in one
// order and do not deadlock when a rolling deploy drops a version (#421).
func PublishDefinitions(
	ctx context.Context,
	writer definitionCatalogWriter,
	definitions []publicworkflow.Definition,
) error {
	rows, err := writer.ListDefinitionCatalog(ctx)
	if err != nil {
		return err
	}

	type catalogWrite struct {
		name, version string
		registered    bool
	}
	writes := make([]catalogWrite, 0, len(definitions)+len(rows))
	liveDefinitions := make(map[string]struct{}, len(definitions))
	for _, definition := range definitions {
		liveDefinitions[definition.Name+"@"+definition.Version] = struct{}{}
		writes = append(writes, catalogWrite{name: definition.Name, version: definition.Version, registered: true})
	}
	for _, row := range rows {
		if _, ok := liveDefinitions[row.DefinitionName+"@"+row.DefinitionVersion]; !ok {
			writes = append(writes, catalogWrite{name: row.DefinitionName, version: row.DefinitionVersion})
		}
	}
	slices.SortFunc(writes, func(left, right catalogWrite) int {
		return cmp.Or(strings.Compare(left.name, right.name), strings.Compare(left.version, right.version))
	})

	for _, write := range writes {
		if write.registered {
			_, err = writer.UpsertDefinitionCatalogEntry(ctx, enginedb.UpsertDefinitionCatalogEntryParams{
				DefinitionName:    write.name,
				DefinitionVersion: write.version,
			})
		} else {
			_, err = writer.DeleteDefinitionCatalogEntry(ctx, enginedb.DeleteDefinitionCatalogEntryParams{
				DefinitionName:    write.name,
				DefinitionVersion: write.version,
			})
		}
		if err != nil {
			return err
		}
	}

	return nil
}

func PublishStoreDefinitions(ctx context.Context, engineStore *store.Store, definitions []publicworkflow.Definition) error {
	tx, err := engineStore.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if err := PublishDefinitions(ctx, tx, definitions); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func HeartbeatDefinitions(
	ctx context.Context,
	writer definitionCatalogWriter,
	definitions []publicworkflow.Definition,
) error {
	for _, definition := range definitions {
		params := enginedb.TouchDefinitionCatalogEntryParams{
			DefinitionName:    definition.Name,
			DefinitionVersion: definition.Version,
		}
		affected, err := writer.TouchDefinitionCatalogEntry(ctx, params)
		if err != nil {
			return err
		}
		if affected > 0 {
			continue
		}
		if _, err := writer.UpsertDefinitionCatalogEntry(ctx, enginedb.UpsertDefinitionCatalogEntryParams{
			DefinitionName:    definition.Name,
			DefinitionVersion: definition.Version,
		}); err != nil {
			return err
		}
	}

	return nil
}

func HeartbeatStoreDefinitions(ctx context.Context, engineStore *store.Store, definitions []publicworkflow.Definition) error {
	tx, err := engineStore.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if err := HeartbeatDefinitions(ctx, tx, definitions); err != nil {
		return err
	}

	return tx.Commit(ctx)
}
