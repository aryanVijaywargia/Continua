// Package coding holds the SQLite schema migrations of the coding agents section.
// internal/coding applies them to a file of its own, coding.db, as the component "coding" of
// schema_versions.
package coding

import "embed"

// Migrations holds the migrations, named NNNN_<name>.sql and numbered from 0001.
//
//go:embed *.sql
var Migrations embed.FS
