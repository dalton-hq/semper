// Package store opens Semper's SQLite database (ARCHITECTURE 7). Every
// connection gets the same pragmas. Open applies the embedded migrations and
// keeps two pools: one write connection for the engine's single writer, and a
// read-only pool for API readers. Meta reads and writes live here too. Typed
// queries for the projections come with the engine (T1.4).
package store
