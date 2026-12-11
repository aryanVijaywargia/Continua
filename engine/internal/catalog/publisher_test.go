package catalog

import (
	"context"
	"slices"
	"testing"

	enginedb "github.com/continua-ai/continua/engine/db/gen/go"
	enginestore "github.com/continua-ai/continua/engine/internal/store"
	enginetest "github.com/continua-ai/continua/engine/internal/testutil"
	engineworkflow "github.com/continua-ai/continua/engine/internal/workflow"
	publicworkflow "github.com/continua-ai/continua/engine/pkg/workflow"
)

func TestPublishStoreDefinitions_MatchesRuntimeRegistry(t *testing.T) {
	db := enginetest.NewTestDatabase(t)
	queries := enginedb.New(db.Pool)
	ctx := context.Background()

	registry, err := engineworkflow.NewRegistry(
		publicworkflow.Definition{
			Name:    "checkout",
			Version: "v1",
			Run: func(publicworkflow.Context) error {
				return nil
			},
		},
		publicworkflow.Definition{
			Name:    "shipping",
			Version: "v2",
			Run: func(publicworkflow.Context) error {
				return nil
			},
		},
	)
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}

	if err := PublishDefinitions(ctx, queries, registry.List()); err != nil {
		t.Fatalf("PublishDefinitions() error = %v", err)
	}

	rows, err := queries.ListDefinitionCatalog(ctx)
	if err != nil {
		t.Fatalf("ListDefinitionCatalog() error = %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 published definitions, got %+v", rows)
	}

	got := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		got[row.DefinitionName+"@"+row.DefinitionVersion] = struct{}{}
	}

	for _, definition := range registry.List() {
		key := definition.Name + "@" + definition.Version
		if _, ok := got[key]; !ok {
			t.Fatalf("expected published catalog to contain %s, got %+v", key, got)
		}
	}
}

func TestPublishStoreDefinitions_RemovesStaleDefinitions(t *testing.T) {
	db := enginetest.NewTestDatabase(t)
	store := enginestore.New(db.Pool)
	ctx := context.Background()

	initialDefinitions := []publicworkflow.Definition{
		{
			Name:    "checkout",
			Version: "v1",
			Run: func(publicworkflow.Context) error {
				return nil
			},
		},
		{
			Name:    "shipping",
			Version: "v2",
			Run: func(publicworkflow.Context) error {
				return nil
			},
		},
	}
	if err := PublishStoreDefinitions(ctx, store, initialDefinitions); err != nil {
		t.Fatalf("PublishStoreDefinitions(initial) error = %v", err)
	}

	if err := PublishStoreDefinitions(ctx, store, initialDefinitions[:1]); err != nil {
		t.Fatalf("PublishStoreDefinitions(updated) error = %v", err)
	}

	rows, err := store.ListDefinitionCatalog(ctx)
	if err != nil {
		t.Fatalf("ListDefinitionCatalog() error = %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected stale definitions to be removed, got %+v", rows)
	}
	if rows[0].DefinitionName != "checkout" || rows[0].DefinitionVersion != "v1" {
		t.Fatalf("unexpected remaining definition %+v", rows[0])
	}
}

// catalogWriteRecorder records the catalog rows that a publish writes, in order.
type catalogWriteRecorder struct {
	rows   []enginedb.EngineDefinitionCatalog
	writes []string
}

func (r *catalogWriteRecorder) UpsertDefinitionCatalogEntry(_ context.Context, arg enginedb.UpsertDefinitionCatalogEntryParams) (enginedb.EngineDefinitionCatalog, error) {
	r.writes = append(r.writes, "upsert "+arg.DefinitionName+"@"+arg.DefinitionVersion)
	return enginedb.EngineDefinitionCatalog{}, nil
}

func (r *catalogWriteRecorder) TouchDefinitionCatalogEntry(context.Context, enginedb.TouchDefinitionCatalogEntryParams) (int64, error) {
	return 1, nil
}

func (r *catalogWriteRecorder) ListDefinitionCatalog(context.Context) ([]enginedb.EngineDefinitionCatalog, error) {
	return r.rows, nil
}

func (r *catalogWriteRecorder) DeleteDefinitionCatalogEntry(_ context.Context, arg enginedb.DeleteDefinitionCatalogEntryParams) (int64, error) {
	r.writes = append(r.writes, "delete "+arg.DefinitionName+"@"+arg.DefinitionVersion)
	return 1, nil
}

// A publish locks catalog rows in (name, version) order, the order a heartbeat uses, so a
// new runtime that drops wf@v1 cannot deadlock with an old runtime that heartbeats wf@v1
// and wf@v2 during a rolling deploy (#421).
func TestPublishDefinitionsWritesRowsInSortedOrder(t *testing.T) {
	t.Parallel()
	recorder := &catalogWriteRecorder{rows: []enginedb.EngineDefinitionCatalog{
		{DefinitionName: "wf", DefinitionVersion: "v2"},
		{DefinitionName: "wf", DefinitionVersion: "v1"},
		{DefinitionName: "a", DefinitionVersion: "v1"},
	}}
	run := func(publicworkflow.Context) error { return nil }
	definitions := []publicworkflow.Definition{
		{Name: "b", Version: "v1", Run: run},
		{Name: "wf", Version: "v2", Run: run},
	}

	if err := PublishDefinitions(context.Background(), recorder, definitions); err != nil {
		t.Fatalf("PublishDefinitions() error = %v", err)
	}

	want := []string{"delete a@v1", "upsert b@v1", "delete wf@v1", "upsert wf@v2"}
	if !slices.Equal(recorder.writes, want) {
		t.Fatalf("catalog writes = %v, want %v", recorder.writes, want)
	}
}
