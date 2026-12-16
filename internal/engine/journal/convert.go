package journal

import (
	"encoding/json"
	"errors"
	"time"
)

// Conversions between the column types of db/schema/engine, as sqlc generates them, and
// the journal's types. They follow those of internal/store/sqlite, whose helpers are
// that package's own.

// codec converts the JSON TEXT columns of one row and keeps every error.
type codec struct {
	err error
}

// encode binds v as a JSON TEXT column. A value that encodes as JSON null, such as a nil
// pointer or slice, binds NULL.
func (c *codec) encode(v any) *string {
	b, err := json.Marshal(v)
	if err != nil {
		c.err = errors.Join(c.err, err)
		return nil
	}
	if string(b) == "null" {
		return nil
	}
	text := string(b)
	return &text
}

// decode reads a JSON TEXT column into v. NULL leaves v as it is.
func (c *codec) decode(text *string, v any) {
	if text != nil {
		c.err = errors.Join(c.err, json.Unmarshal([]byte(*text), v))
	}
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

// flag binds a boolean as INTEGER 0 or 1.
func flag(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
