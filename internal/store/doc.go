// Package store is the platform's database boundary: the Store and Tx interfaces, the
// domain types they read and write, and the logic built on those reads, such as session
// comparison and the session narrative. Package sqlite implements the interfaces on
// one SQLite file. API handlers and ingest use only this package.
package store
