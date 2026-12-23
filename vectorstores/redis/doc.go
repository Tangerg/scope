// Package redis implements a vector store over a Redis index of hashes.
//
// The index covers one prefix, which ends with [vectorstore.SpaceID.StorageKey]
// and a colon, and has no FILTER. It has the field embedding, a FLOAT32 vector
// with the metric COSINE, L2, or IP, and can have content, a TEXT, and
// metadata_terms, a TAG with a comma as its separator. Query takes a filter
// only if the index has metadata_terms, and only one that [keyword.EqualString]
// accepts.
//
// Upsert replaces one hash after the other, each atomically. QueryByScan and
// DeleteMatching find the keys with SCAN, without a snapshot, and count the
// bytes of each key and its metadata. They fail if the metadata of a document
// changes in the meantime.
package redis
