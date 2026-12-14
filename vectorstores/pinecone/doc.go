// Package pinecone stores and ranks precomputed float32 vectors in a ready dense
// serverless Pinecone index tagged with SpaceTag. NewStore verifies the space,
// host, dimensions, and metric through the control plane and owns the data
// connection, not the supplied control client.
//
// Each upsert writes content, the exact metadata_json, and the derived
// metadata_terms together. Query and DeleteWhere support top-level scalar string
// equality. Upsert groups hold at most MaxVectorsPerUpsert vectors in a
// 2,000,000-byte request, and each record's metadata must fit a conservative
// 40,000-byte budget; an oversized record fails before any group is sent. When a
// group's acknowledgment reports only a count, its IDs stay unconfirmed rather
// than guessed.
package pinecone
