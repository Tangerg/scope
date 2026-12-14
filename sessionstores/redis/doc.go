// Package redis stores history in Redis 7 or later through go-redis.
//
// Each session.Batch is one list entry. One Lua script checks the closed gate and
// append receipt, appends the batch, records its digest, and refreshes the
// message TTL; all keys share a conversation hash tag, so it works on Redis
// Cluster. ACL checks precede mutation because Lua errors do not roll back
// writes. Expired messages never remove receipts, and ledger keys need a
// persistence and eviction policy that keeps them for the conversation's life.
//
// Listing scans the complete keyspace: bind ScanNodes to
// ClusterClient.ForEachMaster for a cluster, or visit the single Client
// otherwise. Concurrent mutations can change the listed membership.
package redis
