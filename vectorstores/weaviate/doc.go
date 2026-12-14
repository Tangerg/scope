// Package weaviate stores prepared vectors in a Weaviate collection: search and
// batch writes use gRPC, and schema, metadata, and deletion use one HTTP origin
// that refuses redirects. The Host closes the client.
//
// The collection has exactly one self-provided dense vector named "embedding",
// indexed by HNSW, flat, or dynamic with an explicit distance, and its
// description must equal SpaceID.StorageKey(). Multi-tenancy, references, and
// multivectors are unsupported. Each object holds searchable content, the exact
// metadata JSON, and filterable metadataTerms derived from business fields;
// filters outside that equivalent subset fail before search.
//
// A gRPC batch reply names rejections by position, and the other IDs count as
// acknowledged only once the reply completes. NearVector and Hybrid each issue
// one native search; Hybrid fuses LexicalText and coordinates by relative score.
// DeleteIDs removes named UUIDs and treats 404 as success.
package weaviate
