// Package tidb indexes precomputed vectors in a Host-provisioned SQL table.
// NewStore binds the durable space marker and native fixed vector dimension.
// The Host opens a new Store when reprovisioning the table.
// A positive CreateDimensions provisions a missing table, and an existing
// table must already declare that width; no model, tokenization or embedding call occurs inside the adapter.
// Configured schema, table and column names are native names, not SQL fragments;
// SQL quotes each name so reserved words retain the same catalog identity.
// Each document field must map to a distinct native column.
// Content requires a utf8mb4 TEXT-family column. CheckDocuments and Upsert derive
// its byte capacity from the actual native column type and reject the complete
// batch before writes; the default TEXT schema permits at most 65,535 UTF-8 bytes
// per document. Other server limits, including transaction row size, still apply.
// Cosine vectors must have a finite positive squared norm accumulated in
// float32, on both write and query paths. Nonzero finite coordinates can still
// underflow or overflow in TiDB's native calculation and produce NULL distances.
//
// Query performs native nearest-neighbor ranking without enumerating metadata.
// The stored metadata representation cannot implement exact Core predicates
// natively, so a filtered Query fails with vectorstore.ErrUnsupportedFilter.
// A Host authorized for the whole table can explicitly QueryByScan or DeleteMatching
// using a finite vectorstore.ScanBudget. In the scan transaction, the adapter
// bounds source records and stored ID/metadata bytes. Both operations read the
// metadata once. Deletion retains matched IDs and their original metadata for conflict detection
// until the whole snapshot has passed validation. Native ranking, protocol
// overhead and server work fall outside the payload bound.
//
// Upsert prepares every vector before issuing writes. One failed row reports
// prior native acknowledgments, its unknown status and subsequent unattempted
// rows. The Host owns the DB handle and any decision to reconcile or retry.
// Rebuild unmarked tables; do not label previously unverified coordinates.
package tidb
