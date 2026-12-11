package pg

import (
	"testing"

	"github.com/google/uuid"

	"github.com/continua-ai/continua/internal/store"
)

func TestProjectFilter(t *testing.T) {
	projectID := uuid.New()

	bound := projectFilter(store.BoundScope(projectID))
	if !bound.Valid {
		t.Fatal("expected bound scope to yield a valid project filter")
	}
	if bound.Bytes != projectID {
		t.Fatalf("expected project filter %s, got %s", projectID, bound.Bytes)
	}

	// The zero Scope reads no project rather than every project.
	zero := projectFilter(store.Scope{})
	if !zero.Valid || zero.Bytes != uuid.Nil {
		t.Fatalf("expected the zero scope to filter on the nil project, got %+v", zero)
	}
}
