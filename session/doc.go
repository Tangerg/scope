// Package session defines provider-neutral conversation context contracts and
// model middleware. Persistent backends are separate sessionstores modules, and
// session/inmemory is the reference implementation.
//
// # Appends
//
// A [Transcript] owns the canonical messages of a single append. A [Batch]
// binds one to a direct append ID. Managed turns use their [TurnKey] instead.
// Submit each assistant proposal with all its results, matched by ID and name
// within the exchange. Results may arrive in any order across tool messages.
//
// [Writer] appends a Batch atomically. The same identity returns the original
// [Receipt] or conflicts if the content differs. Retry the original Batch after
// a missing acknowledgment. Clear permanently closes a ConversationID so a
// delayed append cannot resurrect it.
//
// # Middleware
//
// Middleware binds one ConversationID to explicit Reader and Writer
// capabilities. A request supplies the current system prefix and one user-led
// open turn, and stored history supplies prior completed turns; system messages
// are never stored (ErrSystemMessage). A completed invocation appends its final
// assistant message and open turn in one Batch. MiddlewareConfig.Budget checks
// the assembled request before generation, and a context-limit rejection leaves
// the turn uncommitted for the Host to compact. When persistence fails after
// generation, CommitError keeps the Batch and any Receipt so the Host can retry
// without generating again. The Host orders turns; store methods do not isolate a
// whole read, generate, and append sequence.
//
// # Projections and stores
//
// WindowReader is a read projection of complete user-led turns and grants no
// write authority. ContextStore owns the active summary boundary; Compactor
// publishes a summary only against the revision it observed, and Recall reads
// originals through RangeReader. TurnStore serializes managed admission and
// publishes replay messages bound to a run reference, while the run log owns
// execution and recovery. [NewTurnIntent] freezes the system prefix, user
// message and option overrides. Retain that value across admission retries.
package session
