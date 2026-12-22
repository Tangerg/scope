// Package redis stores prepared vectors in Host-owned Redis hashes and ranks them
// with native KNN. NewStore and every operation read the RESP3 FT.INFO
// definition: one unfiltered HASH prefix ending with SpaceID.StorageKey()+":",
// one FLOAT32 VECTOR field (COSINE, L2, or IP), an optional content TEXT field,
// and an optional comma-separated metadata_terms TAG field.
//
// Each hash holds content, vector bytes, canonical metadata_json, and the derived
// metadata_terms, replaced atomically by a Lua script. Writes are pipelined in
// WriteBatchSize groups without a transaction. Query supports top-level scalar
// string equality when the TAG field exists.
//
// QueryByScan and DeleteMatching read no content or vector. They charge each page
// before fetching it, counting its keys and their metadata_json. ScanNodes must cover the complete
// keyspace: use ClusterClient.ForEachMaster, not Ring.ForEachShard, which can
// skip unavailable shards. A scan has no snapshot isolation. DeleteMatching
// re-checks current metadata before each delete, and a later failure can leave
// earlier deletions applied.
package redis
