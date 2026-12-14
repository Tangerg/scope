// Package neo4j stores precomputed vectors on an exclusive Neo4j label. A named
// uniqueness constraint binds the label, ID property, vector space, and width,
// and NewStore never adopts a label without it.
//
// Upsert publishes each batch in one managed transaction. The schema implies no
// vector index: QueryByScan filters and then ranks captured vectors with native
// similarity, charging element IDs, property names, text and metadata strings,
// and float64 coordinates. DeleteMatching locks, re-checks, and deletes within
// one transaction, which a budget error rolls back.
package neo4j
