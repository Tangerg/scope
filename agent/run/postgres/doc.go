// Package postgres stores the logs of runs in PostgreSQL.
//
// Create the tables with [SchemaSQL] first. The caller owns the pool and closes
// its runtimes before the [Store].
package postgres
