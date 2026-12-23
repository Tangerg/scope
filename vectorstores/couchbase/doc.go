// Package couchbase implements a vector store over a Couchbase collection that
// no other writer uses.
//
// The caller creates the collection with the name that
// [StoreConfig.CollectionName] returns. It needs a primary index, which
// [StoreConfig.InitializeSchema] creates, and a server with VECTOR_DISTANCE.
//
// A document ID has at most 246 bytes, and an encoded document at most 20 MiB.
// A coordinate must be in the range of float32, and a cosine vector needs a
// positive squared norm.
//
// QueryByScan and DeleteMatching read every document of the collection, without
// a snapshot, and count the bytes of each row of the result. DeleteMatching
// deletes a document only in the version that it read, and fails at a newer
// one.
package couchbase
