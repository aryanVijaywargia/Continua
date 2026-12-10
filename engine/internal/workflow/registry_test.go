package workflow

import (
	"slices"
	"testing"

	publicworkflow "github.com/continua-ai/continua/engine/pkg/workflow"
)

func TestRegistryLatestUsesNumericAwareVersionOrdering(t *testing.T) {
	run := func(publicworkflow.Context) error { return nil }
	registry, err := NewRegistry(
		publicworkflow.Definition{Name: "demo", Version: "v2", Run: run},
		publicworkflow.Definition{Name: "demo", Version: "v10", Run: run},
		publicworkflow.Definition{Name: "demo", Version: "v3", Run: run},
		publicworkflow.Definition{Name: "other", Version: "v99", Run: run},
	)
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}

	definition, ok := registry.Latest("demo")
	if !ok {
		t.Fatalf("Latest(demo) returned ok=false")
	}
	if definition.Version != "v10" {
		t.Fatalf("Latest(demo) version = %q, want v10", definition.Version)
	}
}

func TestRegistryLatestFallsBackToLexicographicForNonNumericVersions(t *testing.T) {
	run := func(publicworkflow.Context) error { return nil }
	registry, err := NewRegistry(
		publicworkflow.Definition{Name: "demo", Version: "beta", Run: run},
		publicworkflow.Definition{Name: "demo", Version: "alpha", Run: run},
	)
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}

	definition, ok := registry.Latest("demo")
	if !ok {
		t.Fatalf("Latest(demo) returned ok=false")
	}
	if definition.Version != "beta" {
		t.Fatalf("Latest(demo) version = %q, want beta", definition.Version)
	}
}

func TestRegistryLatestMissingDefinition(t *testing.T) {
	registry, err := NewRegistry()
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}

	if _, ok := registry.Latest("missing"); ok {
		t.Fatalf("Latest(missing) returned ok=true")
	}
}

func TestRegistryListSortsByNameThenVersion(t *testing.T) {
	run := func(publicworkflow.Context) error { return nil }
	registry, err := NewRegistry(
		publicworkflow.Definition{Name: "c", Version: "v1", Run: run},
		publicworkflow.Definition{Name: "a", Version: "v2", Run: run},
		publicworkflow.Definition{Name: "b", Version: "v1", Run: run},
		publicworkflow.Definition{Name: "a", Version: "v1", Run: run},
		publicworkflow.Definition{Name: "e", Version: "v1", Run: run},
		publicworkflow.Definition{Name: "d", Version: "v1", Run: run},
	)
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}

	want := []string{"a@v1", "a@v2", "b@v1", "c@v1", "d@v1", "e@v1"}
	// Runtimes upsert the catalog rows in this order, so every runtime must get the same order (#389).
	for range 20 {
		definitions := registry.List()
		got := make([]string, 0, len(definitions))
		for _, definition := range definitions {
			got = append(got, definition.Name+"@"+definition.Version)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("List() = %v, want %v", got, want)
		}
	}
}
