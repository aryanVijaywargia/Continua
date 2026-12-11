package store

import (
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// Scope is the project-read scope resolved for one request. Every scope reads
// exactly one project; the zero Scope reads none.
type Scope struct {
	projectID uuid.UUID
}

// BoundScope returns a scope limited to one project.
func BoundScope(projectID uuid.UUID) Scope {
	return Scope{projectID: projectID}
}

// ProjectID returns the project this scope reads.
func (s Scope) ProjectID() uuid.UUID {
	return s.projectID
}

func (s Scope) nullableProjectFilter() pgtype.UUID {
	return pgtype.UUID{Bytes: s.projectID, Valid: true}
}
