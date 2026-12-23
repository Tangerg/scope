// Package postgres stores the logs of runs in PostgreSQL.
//
// Create the tables with [SchemaSQL] first. The caller owns the pool and closes
// its runtimes before the [Store].
//
// scripts/check-postgres.sh runs the tests that need a database.
package postgres
