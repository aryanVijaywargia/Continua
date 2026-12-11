package store

import (
	"testing"

	"github.com/google/uuid"
)

func TestScopeNullableProjectFilter(t *testing.T) {
	projectID := uuid.New()

	bound := BoundScope(projectID).nullableProjectFilter()
	if !bound.Valid {
		t.Fatal("expected bound scope to yield a valid project filter")
	}
	if bound.Bytes != projectID {
		t.Fatalf("expected project filter %s, got %s", projectID, bound.Bytes)
	}

	// The zero Scope reads no project rather than every project.
	zero := Scope{}.nullableProjectFilter()
	if !zero.Valid || zero.Bytes != uuid.Nil {
		t.Fatalf("expected the zero scope to filter on the nil project, got %+v", zero)
	}
}
