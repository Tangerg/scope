// Package s3vectors implements a vector store over an Amazon S3 Vectors index.
//
// The index has the non-filterable metadata keys that [NonFilterableKeys]
// returns, the data type float32, and the metric cosine or euclidean. A
// document ID has at most 1024 characters. The text and the metadata of a
// document together have at most 40 KiB as JSON, or 100 KiB if the mode of the
// index is ENHANCED. Upsert checks the whole batch before the first request.
//
// Query takes no metadata filter. Scan lists the vectors of the index without a
// snapshot, and counts the bytes of the key, the text, and the metadata of
// each.
package s3vectors
