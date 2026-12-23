// Package azurecosmos implements a vector store over one logical partition of
// an Azure Cosmos DB container.
//
// The container has the single hash partition key /partition_key and a vector
// policy for /embedding with float32 and at most 4096 dimensions. The partition
// key of a [Store] is [vectorstore.SpaceID.StorageKey], a colon, and
// [StoreConfig.PartitionKey], and all of it counts toward the length limit of
// Cosmos DB. A document ID has at most 1023 bytes and none of the characters /
// \ ? #, and an encoded document has at most 2 MiB.
//
// Query takes no metadata filter. Scan and DeleteMatching read the partition
// without a snapshot, and count the bytes of each item after the SDK has read a
// whole page. DeleteMatching deletes an item only in the version that it read,
// and fails at a newer one.
package azurecosmos
