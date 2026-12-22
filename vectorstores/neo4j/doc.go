// Package neo4j stores precomputed vectors on an exclusive Neo4j label. A named
// uniqueness constraint binds the label, ID property, vector space, and width,
// and NewStore never adopts a label without it.
//
// Upsert publishes each batch in one managed transaction and has Neo4j measure
// every vector before the commit. The schema implies no vector index:
// QueryByScan has Neo4j score every node in the scanning statement, and no
// statement returns a vector. Scans charge the strings each row returns: IDs and
// metadata, plus text for a query or element IDs for a deletion. DeleteMatching
// locks, evaluates, and deletes within one transaction, which a budget error
// rolls back.
package neo4j
