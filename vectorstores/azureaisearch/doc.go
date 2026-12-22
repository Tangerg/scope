// Package azureaisearch stores precomputed vectors and ranks them with native
// vector or hybrid search over the Azure AI Search REST API.
//
// The index has four retrievable fields: a sortable, filterable Edm.String key
// without normalization; a searchable content string; a searchable, stored
// Collection(Edm.Single) named Space.StorageKey(), whose vector profile defines
// dimension and metric; and an unindexed string holding the exact Core metadata
// JSON.
//
// Each upload replaces whole records, in batches of at most 1000 actions and
// 16 MiB, and requires per-key acknowledgments; there is no transaction across
// documents. Query requires a same-space vector, and hybrid mode adds
// LexicalText for native RRF; results are ordered by raw score, ties broken by
// ID, with TopK at most 1000. Cosine scores invert to similarity and other scores
// clamp to [0,1]. No metadata filter is supported. Scan counts key, content
// and metadata bytes and is not a snapshot, so quiesce writers when membership must be
// stable. With no predicate compare-and-swap, the adapter offers DeleteIDs but no
// DeleteMatching.
package azureaisearch
