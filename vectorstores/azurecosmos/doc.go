// Package azurecosmos stores precomputed float32 vectors in one native Cosmos
// logical partition. The routing key is Space.StorageKey() + ":" +
// PartitionKey, so one document ID in two equal-width spaces names two items; the
// prefix counts toward Cosmos's partition-key length limit. The routing boundary
// does not restrict other writers with access to the same physical partition.
//
// Construction and every operation read the container policy: /embedding owns the
// float32 width (1 to 4096) and metric, and /partition_key must be a single Hash
// key. Each item, at most 2 MiB, carries the exact Core metadata JSON.
//
// Query issues a native VectorDistance TOP query ordered by raw score and
// supports no metadata filter. Scans read no vector and count the raw bytes of the
// fields they project, though the SDK buffers one native page before its items are
// charged, and its pages do not form a snapshot. DeleteMatching deletes each
// scanned item with its observed ETag as If-Match, so a replacement is never
// deleted by a stale scan. Requests are independent and are not retried by the
// adapter.
package azurecosmos
