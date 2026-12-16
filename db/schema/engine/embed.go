// Package engine holds the SQLite schema migrations of the engine v2 journal (#457).
// internal/engine/journal applies them on the first engine write, as the component
// "engine" of schema_versions.
package engine

import "embed"

// Migrations holds the engine migrations, named NNNN_<name>.sql and numbered from 0001.
//
//go:embed *.sql
var Migrations embed.FS
