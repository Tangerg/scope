// Package neo4j stores history through the official Neo4j driver, which it does
// not close.
//
// Each append node holds the canonical bytes and digest of one [session.Batch],
// and a unique conversation node owns closure and the last append sequence.
// Append, Clear, and Read take a write lock on that node before reading
// dependent state, since read-committed isolation alone cannot prevent a
// competing append or closure. NewStore verifies the uniqueness constraints that
// InitializeSchema creates, and each Append is one transaction.
package neo4j
