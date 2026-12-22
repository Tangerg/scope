// Package oracle opens a [sqlstore.Store] over a Host-provisioned Oracle table
// with a durable space marker and a fixed native vector width.
//
// Configured schema, table, and column names use Oracle's uppercase identity, and
// each document field maps to its own column. Content requires a non-null CLOB
// in an AL32UTF8 database, checked before schema creation because driver
// conversion can silently replace unsupported characters; metadata keeps exact
// bytes in a BLOB. With go-ora v3.0.1 against Oracle Database Free 23, cached
// fast login can return EOF on the second connection; set FAST LOGIN=false in the
// DSN.
package oracle
