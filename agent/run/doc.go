// Package run executes deterministic Programs against an append-only tree log.
// Store.Append acknowledges every Step, whose Transition is the one record of
// the Effects it declares, before any of them is dispatched, and every
// settlement before another Step can consume it. A Checkpoint materializes its
// prefix: recovery starts from the newest one, re-executes only the Steps after
// it, and rejects code whose replayed Transition differs from the log. The
// Checkpoint is the authority for its prefix: recovery never re-executes the
// Steps it covers, so nondeterministic code is detected only in Steps after
// the newest Checkpoint.
// Retained inputs, successful outputs and unaddressed Signals must satisfy
// their bound Program's Descriptor before recovery acquires a writer Epoch.
// Wait answers belong to their Wait's schema; Definition.Restore owns only
// the opaque execution state.
//
// A Runtime owns the host Build identity. Its Compiler capability lets strategy
// packages freeze declarations into Program references without exposing the
// Runtime's execution authority. Bind is the atomic construction API for custom
// Definitions. BindingConfig.Children supplies static child programs; dynamic
// references go through the configured resolver. Revision identifies the opaque callbacks Steps run; declarative
// configuration is digested automatically, and Effect-side collaborators do not
// affect replay. Changing Build, Revision, a declaration, or a child reference
// changes the Program reference.
//
// A Step declares each dispatcher Effect with its EffectPolicy through
// NewDispatcherEffect: whether recovery may repeat it under the same identity,
// and the capabilities it requires from the Start grant. The policy is
// committed with the Step and compared on replay, so no Dispatcher or
// middleware can supply or change it. Config.DispatchMiddlewares decorate every
// dispatch of every Program, the Runtime's one cross-cutting point; they
// observe and shape execution, never policy.
//
// Start is durable and detached from the request context after admission. Reuse
// the same StartID to retry submission; a conflicting declaration is rejected.
// Recover explicitly acquires a new writer Epoch; Restorable runs the same
// restoration without one. A duplicate Start never takes over another writer. Run instead attaches the foreground operation to its
// context and joins and releases its anonymous local writer before returning.
// An interrupted Run returns RuntimeError with the durable recovery identity.
// Await checks its observation context before reading and before returning a
// result, so concurrent completion cannot conceal caller cancellation. A later
// observation can still read the committed outcome.
// Close cancels and joins local work without declaring an uncertain
// external operation stopped; pending Effects remain in the durable log.
// ReleaseTree joins an exited root's local writer before relinquishing it;
// a writer already stopped by Close can be released even without a root Exit.
//
// Process paths own ancestry. A child key cannot be reused within its parent's
// lifetime because that would also reuse Effect identities, so each parent
// keeps every key it has started with the LSN of that child's Started record.
// The set grows with every child started and is bounded only when
// TreeLimits.MaxChildren is. A child's state leaves the tree once its Exit is
// consumed and Reaped is appended; Runtime.Answered then reads only the history
// of that child's subtree, from its Started record to its Reaped record.
//
// Completion carries a definite Effect outcome. An Unknown outcome stays pending
// until explicit resolution or a permitted replay under the same EffectID.
// Exit and Result are published only after all descendants have exited and no
// Step, dispatch, or child start of the process remains in flight, including
// after cancellation or failure. A terminated process does not wait for Host
// resolution: the termination it recorded decides its Exit, and each Unknown
// Effect stays Unknown in its history, and in Inspection until the process is
// reaped. Exit closes that history, so the outcome can no longer be resolved
// there. Yield declares local Wait values directly; the inbox never contains a
// wait-opening handshake.
// A WaitKey permanently identifies its first question, answer schema and byte
// limit. Withdrawal stops answer admission but retains that contract in the
// process and its Checkpoints; reintroduction must repeat it exactly. An
// answered key cannot reopen, so a new question requires a new key.
// Retained contracts grow with the process's distinct WaitKeys until reaping.
// Checkpoints derive lifetime process counts and child grants from child starts.
// When a subtree is reaped its parent retains its grant and descendant count.
//
// Store.Load serves recovery and Store.Read serves history, so the cost of
// each is bounded by what it returns rather than by the age of the tree.
// Runtime.Watch follows committed tree inspections from a single recovery cut.
// Observe reads history after an LSN and remains valid across recovery; a tree
// this Runtime writes wakes its observers on commit. Runtime.History reads the
// complete log for projections that need facts a Checkpoint no longer carries.
// Observation of an already exited tree ends at the head confirmed on its first
// pull, including recovery activations committed after the root's Exit.
// Hosts own log retention. Config.Deltas is the separate best-effort stream:
// channel saturation may drop increments but cannot change committed usage or
// outcomes. Keep the channel open until Close returns.
package run
