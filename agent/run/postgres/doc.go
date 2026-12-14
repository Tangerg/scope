// Package postgres appends run records and optional Host writes in one PostgreSQL
// transaction. The append-only log is the only durable fact, and a per-root
// advisory lock serializes creation and every append against its head.
//
// Install SchemaSQL in a dedicated Host-owned namespace before calling New. The
// Host owns the pool and joins its runtimes before closing a Store. Load finds
// the newest checkpoint through a partial index, and Read streams history from
// one snapshot.
//
// Config.Prepare derives its mutation solely from the exact Batch and runs only
// for a new append, inside the root's transaction; a byte-exact retry is
// acknowledged without repeating it. Prepare and Apply must not contact remote
// services or commit, because those effects cannot roll back. Run
// scripts/check-postgres.sh for the database and process-crash checks.
package postgres
