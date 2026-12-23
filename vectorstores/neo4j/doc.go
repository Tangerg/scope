// Package neo4j implements a vector store over the nodes of a Neo4j label that
// no other writer uses.
//
// The label needs a uniqueness constraint on the ID property, whose name is
// derived from the label, the property, the space, and the width.
// [StoreConfig.InitializeSchema] creates it. No vector index is used.
//
// Upsert writes a batch in one transaction. QueryByScan and DeleteMatching read
// every node of the label, and count the bytes of its ID and its metadata.
// QueryByScan also counts the text, and DeleteMatching the element ID.
// DeleteMatching locks every node of the label, and deletes every match or
// none.
package neo4j
