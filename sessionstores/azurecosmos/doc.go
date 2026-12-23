// Package azurecosmos implements a session store over an Azure Cosmos DB
// container.
//
// The container has the single hash partition key [PartitionKeyPath], and its
// account allows strong consistency. NewStore verifies both. The items of the
// store never expire, whatever the default time to live of the container is.
//
// An encoded batch has at most 2 MiB, and an append ID at most 762 bytes.
package azurecosmos
