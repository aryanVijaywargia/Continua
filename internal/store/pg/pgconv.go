package pg

import (
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/continua-ai/continua/internal/store"
)

// Conversions between the pgtype values sqlc generates and the domain types.

// projectFilter binds the project a scope reads to the project_filter_id parameter
// of the sqlc reads.
func projectFilter(scope store.Scope) pgtype.UUID {
	return pgUUID(scope.ProjectID())
}

func pgUUID(value uuid.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: value, Valid: true}
}

func pgUUIDOrNull(value *uuid.UUID) pgtype.UUID {
	if value == nil {
		return pgtype.UUID{}
	}
	return pgUUID(*value)
}

func uuidPtr(value pgtype.UUID) *uuid.UUID {
	if !value.Valid {
		return nil
	}
	id := uuid.UUID(value.Bytes)
	return &id
}

func pgTimeOrNull(value *time.Time) pgtype.Timestamptz {
	if value == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *value, Valid: true}
}

func timePtr(value pgtype.Timestamptz) *time.Time {
	if !value.Valid {
		return nil
	}
	return &value.Time
}

// numericPtr reads a NUMERIC as a float64. NULL reads as nil, and so does a value past
// float64's range, the one case Float64Value fails on.
func numericPtr(value pgtype.Numeric) *float64 {
	f, err := value.Float64Value()
	if err != nil || !f.Valid {
		return nil
	}
	return &f.Float64
}

// pgNumericOrNull writes a float64 as a NUMERIC through its shortest decimal text, so a
// cost of $0.0000004 is not 0 (#373). It fails only on ±Inf.
func pgNumericOrNull(value *float64) (pgtype.Numeric, error) {
	var n pgtype.Numeric
	if value == nil {
		return n, nil
	}
	err := n.Scan(strconv.FormatFloat(*value, 'f', -1, 64))
	return n, err
}
