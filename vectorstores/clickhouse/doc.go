// Package clickhouse stores and ranks precomputed vectors with clickhouse-go v2
// over native TCP; the Host owns the database/sql pool. The physical table is
// Space.StorageKey() + "_" + TableName, so spaces of equal width never share a
// table.
//
// The table is an unpartitioned ReplacingMergeTree ordered only by ID, with three
// String columns, an Array(Float32) embedding, and vec_len and vec_finite
// constraints; vec_len owns the width. Metadata is one exact Core JSON string.
// The adapter relies on native experimental transactions, which require Keeper,
// and every concurrent reader and writer must use transactions to share its
// snapshot guarantees.
//
// Upsert sends one synchronous INSERT with implicit_transaction, so a rejected
// batch publishes no rows and a lost acknowledgment leaves every ID unconfirmed;
// FINAL reads choose the current version. Query runs one exact ORDER BY distance
// statement without an approximate index and supports no metadata filter. Scan
// charges every ID, text, and metadata byte it reads. DeleteMatching reads no
// text and validates its whole
// bounded selection before the first delete, inside one transaction.
package clickhouse
