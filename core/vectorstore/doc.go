// Package vectorstore defines the raw, space-bound database capabilities.
// [Upserter] writes prepared records and [Querier] ranks prepared coordinates.
// A store maps each native hit to a [Score] and adds it to a [Ranking], which
// alone decides the order, threshold, and limit of the answer.
// Semantic text encoding and ingestion belong to rag/vector and rag/index.
// [IDDeleter] and [FilterDeleter] are independent optional operations.
// Unsupported native predicates must fail without enumerating source documents.
// [ScanBudget] grants an explicit, finite exception on backends that support it.
// Scan enumerates documents under [ScanRequest]; QueryByScan ranks a [Query]
// under an explicit [ScanBudget]. A store that also implements [Querier] refuses
// a QueryByScan without a predicate, because Query already answers it. Consumers
// declare the narrow capability they use.
//
// # Adapters
//
// Every adapter keeps these rules, so its package states only what differs.
//
// The Host provisions the native resource and owns its client, credentials,
// topology, retries, and timeouts. An adapter never alters an existing
// resource; [CreateDimensions], where offered, only provisions a missing one.
//
// A store binds its encoder space, width, and metric once, at construction,
// from a marker of the [SpaceID] in the native schema. A resource without the
// marker is rebuilt, never relabeled, and reprovisioning requires a new store.
//
// A successful native call does not prove a completed operation. A batch
// endpoint can answer success with rejected items, so a per-item reply must
// confirm every record sent. A timeout, a lost shard, or degraded coverage can
// return a partial result as success, so a read fails unless the service says
// it is complete. An approximate query returns candidates, never every match,
// so it cannot enumerate a filter.
package vectorstore
