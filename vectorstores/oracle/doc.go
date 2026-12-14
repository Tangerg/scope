// Package oracle stores precomputed vectors in a Host-provisioned Oracle table
// with a durable space marker and a fixed native vector width.
//
// Configured schema, table, and column names use Oracle's uppercase identity, and
// each document field maps to its own column. Content requires a non-null CLOB
// in an AL32UTF8 database, checked before schema creation because driver
// conversion can silently replace unsupported characters; metadata keeps exact
// bytes in a BLOB. With go-ora v3.0.1 against Oracle Database Free 23, cached
// fast login can return EOF on the second connection; set FAST LOGIN=false in the
// DSN.
//
// Query ranks natively and supports no metadata filter. QueryByScan and
// DeleteMatching read metadata once in one scan transaction, charging stored ID
// and metadata bytes, and DeleteMatching keeps its matched IDs until the whole
// selection is validated. A failed Upsert row reports the acknowledged rows
// before it, its own unknown status, and the unattempted rows after it.
package oracle
