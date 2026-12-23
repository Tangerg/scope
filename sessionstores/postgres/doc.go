// Package postgres implements a session store over PostgreSQL, with
// [session.ContextStore], [session.RangeReader], and [session.TurnStore].
//
// The encoding of the database is UTF8. [StoreConfig.InitializeSchema] creates
// the tables, and NewStore verifies the types of their columns.
package postgres
