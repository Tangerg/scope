// Package typesense ranks precomputed vectors in a Typesense collection that
// declares SpaceField(space) beside its content, metadata, and cosine embedding
// fields. Native automatic embedding is rejected.
//
// Query uses native vector ranking or, with explicit LexicalText, native hybrid
// fusion, and supports no metadata filter. QueryByScan exports the collection
// under a grant; export and ranking share no snapshot. Upsert checks the native
// IDs in each import acknowledgment against the submitted keys.
package typesense
