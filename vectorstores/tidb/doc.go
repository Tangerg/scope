// Package tidb stores precomputed vectors in a Host-provisioned TiDB table with a
// durable space marker and a fixed native vector width.
//
// Configured schema, table, and column names are quoted native identifiers, and
// each document field maps to its own column. Content requires a utf8mb4
// TEXT-family column whose byte capacity, 65,535 for TEXT, is checked for the
// whole batch before writes. Cosine vectors need a finite positive float32
// squared norm; TiDB can still return NULL distances when its own arithmetic
// overflows.
//
// Query ranks natively and supports no metadata filter. QueryByScan and
// DeleteMatching read metadata once in one scan transaction, charging stored ID
// and metadata bytes, and DeleteMatching keeps the matched metadata to detect
// conflicts until the whole selection is validated. A failed Upsert row reports
// the acknowledged rows before it, its own unknown status, and the unattempted
// rows after it.
package tidb
