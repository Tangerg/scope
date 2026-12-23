// Package postgres implements a vector store over the PostgreSQL protocol. The
// packages pgvector and cockroachdb open a [Store].
//
// The table has four columns, all NOT NULL and without a default: id, which is
// BYTEA and the primary key, content, the metadata, which is BYTEA, and
// embedding, a vector of a fixed width. A CHECK constraint named after
// [vectorstore.SpaceID.StorageKey] binds the table to its space. Content cannot
// contain NUL.
//
// Query takes no metadata filter. Scan reads the whole table in one
// serializable transaction, and counts the bytes of the ID, the content, and
// the metadata of each row. Upsert writes a batch in one transaction. If the
// answer to its commit is lost, every ID of the batch is unconfirmed.
package postgres
