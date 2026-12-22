// Package tidb opens a [sqlstore.Store] over a Host-provisioned TiDB table with
// a durable space marker and a fixed native vector width.
//
// Configured schema, table, and column names are quoted native identifiers, and
// each document field maps to its own column. Content requires a utf8mb4
// TEXT-family column whose byte capacity, 65,535 for TEXT, is checked for the
// whole batch before writes. Metadata requires a LONGBLOB NOT NULL column,
// which keeps the exact encoding a filtered deletion compares to detect
// conflicting writers.
//
// Cosine vectors need a finite positive float32 squared norm; TiDB can still
// return NULL distances when its own arithmetic overflows.
package tidb
