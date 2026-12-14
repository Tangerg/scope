// Package postgres owns the pgwire vector store shared by the pgvector and
// cockroachdb backends: execution, transactions, and conversion to the Core
// contracts. Each backend's NewStore provisions its native schema and returns
// this Store.
//
// The table has exactly four non-null columns without defaults: a binary id
// primary key (BYTEA or BYTES), text content, binary metadata holding the exact
// Core JSON, and a fixed-width vector embedding. A named CHECK constraint carries
// the bound space ID, and the deployed vector width is the only width. Content
// cannot contain NUL.
//
// Query ranks with native distance and TopK and supports no metadata filter, so
// Store does not implement FilterDeleter. Scan checks completeness in one
// read-only transaction before loading records. Upsert writes each batch in one
// transaction; a lost commit acknowledgment leaves every submitted ID
// unconfirmed.
package postgres
