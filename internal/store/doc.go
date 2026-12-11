// Package store is the platform's database boundary: the Store and Tx interfaces, the
// domain types they read and write, and the logic built on those reads, such as session
// comparison and the session narrative. Package pg implements the interfaces on
// Postgres. API handlers, ingest and the maintenance timer use only this package.
//
// The engine projector remains the primary writer for projected engine trace
// detail and projection-state fields. Purge, retention and repair are its only
// co-writers, and they write through the projection Writer in engine/pkg/projection.
package store
