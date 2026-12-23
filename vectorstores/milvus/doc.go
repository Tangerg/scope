// Package milvus implements a vector store over a Milvus collection.
//
// The description of the collection is [vectorstore.SpaceID.StorageKey]. Its
// fields are exactly id, the VARCHAR primary key, content and metadata, both
// VARCHAR, and vector, a FLOAT_VECTOR with one finished index and the metric
// COSINE, IP, or L2. The collection has no automatic ID, dynamic field, or
// function, and no field is nullable, has a default, or is a partition or
// clustering key. A value that is longer than its VARCHAR is an error.
//
// Query takes no metadata filter. QueryByScan reads the ID and the metadata of
// every document without a snapshot, counts their bytes, and then ranks the
// matches.
package milvus
