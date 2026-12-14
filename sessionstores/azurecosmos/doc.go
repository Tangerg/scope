// Package azurecosmos stores history in an Azure Cosmos DB for NoSQL container,
// which it does not close.
//
// The container must use /conversation_id as its hash partition key and its
// account must support Strong consistency, which NewStore verifies and every
// request asks for. Multi-region writes with asynchronous conflict resolution
// cannot provide the single-owner append and permanent closure this Store needs.
//
// A permanent conversation document owns closure and append order. Append
// compares its ETag and creates one batch item in the same partition
// transaction, so the service's transactional payload limit applies to a whole
// batch. Clear closes that document atomically before removing payload items
// across several transactions, and reads recheck closure so they never expose a
// partially cleared conversation. Receipt and gate items disable TTL.
package azurecosmos
