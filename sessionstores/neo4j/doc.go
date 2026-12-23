// Package neo4j implements a session store over a Neo4j database.
//
// [StoreConfig.InitializeSchema] creates the uniqueness constraints that the
// store needs, and NewStore verifies them. Read locks a conversation by writing
// to its node, so it needs permission to write.
package neo4j
