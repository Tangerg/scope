// Package session defines provider-neutral conversation context contracts and
// model middleware. Persistent backends live in independent sessionstores
// modules; the reference implementation lives in session/inmemory.
//
// Each Batch owns an immutable append identity and canonical message snapshot.
// Writer atomically accepts the complete batch, including its deduplication
// evidence, and returns a Receipt. A retry submits the same Batch: identical
// content returns the same receipt, while different content conflicts. Missing
// acknowledgment never authorizes a new append identity. Message retention in
// an open conversation must not discard receipt evidence. Clear permanently
// closes a ConversationID, so
// delayed appends cannot resurrect a deleted conversation. A new conversation needs a
// new identity.
//
// Middleware binds one ConversationID to explicit Reader and Writer
// capabilities. Requests supply a current system prefix and one user-led open
// turn. Stored history excludes system messages: Batch and DecodeMessages reject
// them with ErrSystemMessage, so a stored prompt cannot compete with the
// request's. Tool follow-ups resubmit that turn's user message, assistant tool
// calls, and tool results. The stored history supplies prior completed turns;
// a completed invocation appends its final assistant and open turn in one
// Batch. Configure MiddlewareConfig.Budget to check the assembled request
// before generation. A context-limit rejection leaves the turn uncommitted,
// so the host can compact the active view before resubmitting it.
// Callers supplying a complete transcript use the undecorated model.
//
// CommitError preserves the Batch and any confirmed Receipt after generation
// succeeds but persistence fails. A host can retry that Batch without repeating
// model generation. The completed response and usage remain available to the
// caller. Invalid input fails before store or provider I/O.
//
// WindowReader is a read projection that retains complete user-led turns,
// including their tool exchanges. Compose it with an explicit Writer; a read
// projection does not acquire write authority. The host owns conversation turn
// ordering: concurrent-safe store methods do not isolate the entire
// Read/model/Append sequence across calls or host instances.
//
// ContextStore owns the active summary boundary over original messages.
// Compactor publishes a summary only against the revision it observed. Recall
// reads original messages through RangeReader, including covered messages.
//
// TurnStore serializes managed admission and publishes immutable replay
// messages associated with a run reference. The run log owns model and tool
// execution, waiting, and recovery. Host applications own product session
// identity, access, routing, and presentation.
package session
