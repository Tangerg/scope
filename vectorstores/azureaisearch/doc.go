// Package azureaisearch implements a vector store over the REST API of Azure AI
// Search.
//
// The index has exactly four fields, all retrievable: the key, a filterable and
// sortable Edm.String without a normalizer; the content, a searchable
// Edm.String; the vector, a stored Collection(Edm.Single) named
// [vectorstore.SpaceID.StorageKey], whose profile sets the metric; and the
// metadata, an Edm.String that is not indexed.
//
// A document ID has at most 1024 letters, digits, and the characters -, _, and
// =, and does not start with _. Query takes no metadata filter and returns at
// most 1000 results. A hybrid search uses Reciprocal Rank Fusion. Upsert and
// DeleteIDs send 1000 documents in a request, and fail before the first one if
// a request would exceed 16 MiB.
//
// Scan reads the index in the order of the key, without a snapshot, and counts
// the bytes of the key, the content, and the metadata of each document.
package azureaisearch
