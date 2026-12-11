// Package schema holds the SQLite schema migrations of the platform.
package schema

import "embed"

// Platform holds the platform migrations, named NNNN_<name>.sql and numbered from 0001.
//
//go:embed *.sql
var Platform embed.FS
