// Package postgres stores history through a caller-owned pgx pool.
//
// Each [session.Batch] is one row holding its append ID, digest, and canonical
// JSON in BYTEA, because JSONB cannot preserve the complete Core wire
// vocabulary. The conversation row owns closure and serializes appends with
// SELECT FOR UPDATE, and the receipt commits with the payload. InitializeSchema
// creates the conversation, append, and turn tables; direct appends and managed
// turns take the same lock. A turn stores its intent, the original message range
// it used, and the summary at admission, so later compaction never changes a
// replayed input.
package postgres
