// Package mongodb implements a vector store over a MongoDB collection with a
// Vector Search index.
//
// The index is a vectorSearch index with the status READY. It has one vector
// field, named [vectorstore.SpaceID.StorageKey], and the filter field _id.
// Query and DeleteWhere take only a filter that [keyword.EqualString] accepts,
// and need the filter field metadata_terms. DeleteWhere also needs an ordinary
// ascending index of metadata_terms.
//
// A vector needs a nonzero magnitude for cosine and a magnitude of one for
// dotProduct. A document of another space in the same collection is ignored,
// and Upsert fails instead of replacing it.
//
// QueryByScan and DeleteMatching see no snapshot, and count the bytes of the
// BSON of each ID and its metadata. DeleteMatching keeps a document whose
// metadata changed after it was read.
package mongodb
