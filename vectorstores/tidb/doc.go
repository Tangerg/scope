// Package tidb opens a [sqlstore.Store] over a TiDB table.
//
// The table is a [sqlstore.MySQLTable]. Its content is a utf8mb4 column of a
// TEXT type, and its metadata is LONGBLOB NOT NULL. A query uses no vector
// index and ranks every row in TiKV. A cosine vector needs a finite, positive
// squared norm in float32.
package tidb
