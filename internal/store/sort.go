package store

// SortDirection controls ascending or descending ordering. Any value but
// SortDirectionAsc sorts descending.
type SortDirection string

const (
	SortDirectionAsc  SortDirection = "asc"
	SortDirectionDesc SortDirection = "desc"
)
