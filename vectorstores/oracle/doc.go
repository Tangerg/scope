// Package oracle indexes precomputed vectors in a Host-provisioned SQL table.
// NewStore binds the durable space marker and native fixed vector dimension.
// The Host opens a new Store when reprovisioning the table.
// A positive CreateDimensions provisions a missing table, and an existing
// table must already declare that width; no model, tokenization or embedding call occurs inside the adapter.
// Configured schema, table and column names use Oracle's uppercase identity;
// SQL quotes that canonical name so reserved words remain valid identifiers.
// Each document field must map to a distinct native column.
// Content requires a non-null CLOB in an AL32UTF8 database. Construction checks
// the character set before optional schema creation because driver conversion
// can silently replace unsupported Unicode characters. Metadata retains exact
// encoded bytes in BLOB.
// With go-ora v3.0.1 and Oracle Database Free 23, cached fast login can
// return EOF on the second connection. The Host can select standard login
// with FAST LOGIN=false in its DSN.
//
// Query performs native nearest-neighbor ranking without enumerating metadata.
// The stored metadata representation cannot implement exact Core predicates
// natively, so a filtered Query fails with vectorstore.ErrUnsupportedFilter.
// A Host authorized for the whole table can explicitly QueryByScan or DeleteMatching
// using a finite vectorstore.ScanBudget. In the scan transaction, the adapter
// bounds source records and ID/metadata payload bytes. QueryByScan reads that
// payload once. DeleteMatching reads it twice to validate every row before
// the first deletion. Native ranking, protocol overhead and server work fall
// outside the payload bound. On exhaustion there is no partial result.
//
// Upsert prepares every vector before issuing writes. One failed row reports
// prior native acknowledgments, its unknown status and subsequent unattempted
// rows. The Host owns the DB handle and any decision to reconcile or retry.
// Rebuild unmarked tables; do not label previously unverified coordinates.
package oracle
