// Package oracle opens a [sqlstore.Store] over an Oracle table.
//
// Names are converted to upper case. The ID column is RAW(2000) and the primary
// key, the content is CLOB NOT NULL in a database with the character set
// AL32UTF8, the metadata is BLOB NOT NULL, and the embedding is VECTOR(n,
// FLOAT32). A CHECK constraint named after [vectorstore.SpaceID.StorageKey]
// binds the table to its space.
//
// DeleteMatching locks the table, and fails at once if another transaction
// holds a lock on it.
package oracle
