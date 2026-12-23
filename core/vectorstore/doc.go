// Package vectorstore defines the operations of a vector database. Each
// operation is an interface of its own, and a store implements those its
// backend supports.
//
// # Adapters
//
// Every adapter keeps these rules, so its package states only what differs.
//
// The caller provisions the native resource and owns its client, credentials,
// retries, and timeouts. An adapter never alters an existing resource;
// [CreateDimensions], where offered, only creates a missing one.
//
// A store binds its encoder space, width, and metric at construction, from a
// marker of the [SpaceID] in the native schema. A resource without the marker
// is rebuilt, never relabeled, and a resource provisioned again needs a new
// store.
//
// A native success does not prove that an operation is complete. A batch
// endpoint may answer success with rejected items, so every record sent needs
// its own confirmation. A timeout, a lost shard, or degraded coverage may
// return part of a result as success, so a read fails unless the service says
// it is complete. A deletion that fails may have removed some of the documents.
//
// A filter the backend cannot express fails with [ErrUnsupportedFilter]. It
// never turns into a read of the whole source, which needs a [ScanBudget] from
// the caller, and an approximate query cannot stand in for such a read, because
// it returns candidates rather than every match. A store that implements
// [Querier] refuses a ranked scan without a predicate, because Query answers
// it.
package vectorstore
