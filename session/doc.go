// Package session defines provider-neutral conversation context contracts and
// model middleware. Persistent backends are separate sessionstores modules, and
// session/inmemory is the reference implementation.
//
// # Direct appends
//
// Direct turns write a [Batch] under an [AppendID]. Submit each assistant
// proposal with all its results, matched by ID and name within the exchange;
// results may arrive in any order across tool messages. After a missing
// acknowledgment, retry the original Batch.
//
// [Middleware] replays history around a model: a request supplies the current
// system prefix and one user-led open turn, and stored history supplies the
// completed turns before it. A completed invocation appends its open turn and
// final assistant message in one Batch.
//
// # Managed turns
//
// A [TurnStore] admits one turn at a time under a [TurnKey] and publishes
// replay messages bound to a run reference, while the run log owns execution
// and recovery. Retain the [TurnIntent] across admission retries.
//
// # Compaction
//
// Compaction never rewrites history. A [ContextStore] owns the active summary
// boundary, and a [RangeReader] still reads the original messages behind it.
package session
