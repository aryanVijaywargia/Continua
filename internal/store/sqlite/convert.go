package sqlite

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Conversions between the column types of db/schema/0001_init.sql, as sqlc generates
// them, and the domain types.

// newID returns a time-ordered UUIDv7 for a new row: random v4 keys insert into
// random B-tree pages and halve ingest throughput (#447).
func newID() uuid.UUID {
	return uuid.Must(uuid.NewV7())
}

// fromMicros reads a time column, in microseconds since the Unix epoch, as UTC.
func fromMicros(us int64) time.Time {
	return time.UnixMicro(us).UTC()
}

func fromMicrosPtr(us *int64) *time.Time {
	if us == nil {
		return nil
	}
	t := fromMicros(*us)
	return &t
}

func microsPtr(t *time.Time) *int64 {
	if t == nil {
		return nil
	}
	us := t.UnixMicro()
	return &us
}

// jsonText binds a JSON document as TEXT. A []byte would bind as a BLOB, which the
// STRICT TEXT columns refuse. nil binds NULL.
func jsonText(doc json.RawMessage) *string {
	if doc == nil {
		return nil
	}
	text := string(doc)
	return &text
}

func jsonRaw(text *string) json.RawMessage {
	if text == nil {
		return nil
	}
	return json.RawMessage(*text)
}

// integer is the Go types of the INTEGER columns that the domain types narrow.
type integer interface {
	~int16 | ~int32 | ~int64
}

// intPtr converts a nullable integer between widths. A value that the store wrote
// fits the narrower type.
func intPtr[To, From integer](v *From) *To {
	if v == nil {
		return nil
	}
	converted := To(*v)
	return &converted
}

// boolInt binds a boolean as INTEGER 0 or 1.
func boolInt(b *bool) *int64 {
	if b == nil {
		return nil
	}
	var v int64
	if *b {
		v = 1
	}
	return &v
}

func intBool(v *int64) *bool {
	if v == nil {
		return nil
	}
	b := *v != 0
	return &b
}

// float32Ptr narrows a cost to the float32 that session comparison reports.
func float32Ptr(v *float64) *float32 {
	if v == nil {
		return nil
	}
	narrowed := float32(*v)
	return &narrowed
}
