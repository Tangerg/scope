// Package elastic implements a vector store over the protocol that
// Elasticsearch and OpenSearch share. An [Engine] supplies what differs between
// them.
//
// # Index
//
// The mapping is strict, stores a complete _source, holds the
// [vectorstore.SpaceID] in _meta.scope_vector_space, and declares exactly these
// fields:
//
//   - content, a text field
//   - embedding, as the engine requires it
//   - metadata_json, a keyword field with index and doc_values set to false
//
// An ingest pipeline, required routing, a runtime or derived field, or a
// dynamic template is an error. The document ID is the _id and has at most 512
// bytes.
//
// # Operations
//
// Query takes no metadata filter. QueryByScan reads the metadata of every
// document in a scroll, which is a snapshot, and then searches among the
// matches. DeleteMatching deletes a match only in the version that it read, and
// fails at a newer one. A scan counts the bytes of the responses.
package elastic
