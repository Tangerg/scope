// Package run executes deterministic Programs against an append-only tree log.
//
// # Programs
//
// A [Build] identifies the code a Host runs. Strategy packages compile their
// declarations under a Build, and [Build.Bind] binds a custom Definition; both
// yield a Program without a Runtime. A Runtime accepts only Programs of its own
// Build. BindingConfig.Children supplies static child programs, and dynamic
// references go through the configured resolver. Changing Build, Revision, a
// declaration, or a child reference changes the Program reference.
//
// Within a parent, each static [ProgramRef] must resolve to one binding.
// Compile a shared child once and reuse its [Program] in each role. Give
// distinct receivers distinct stable program names. Other parents and hosts
// rebuilding a tree for recovery can bind the same declarations independently.
//
// # Steps, Effects, and recovery
//
// Use [encoding/json/v2] to transport durable values. Payload numbers and
// record coordinates retain their exact representation inside an enclosing
// encoder. [Payload.JSON] returns an independent copy when raw bytes are needed.
//
// Pass the value returned by [Descriptor.AdmitInput], [Descriptor.AdmitOutput],
// [Descriptor.AdmitSignal] or [Wait.AdmitAnswer] to the next consumer.
// The same immutable payload can reuse its last successful schema check
// while that contract is live. Replacing the bytes or decoding from storage
// starts a fresh check. Program binding and resource limits still apply.
//
// [Execution.Snapshot] captures only what committed Steps changed. A process
// that has not stepped has no state: recovery starts it again from its input.
// Definition.Restore receives a [RestorePoint] with the process input, the
// state, and the original identities of all Effects awaiting consumption. A
// child start is not among them: the parent's own key names the child it
// awaits. For manual replay, [ProcessCheckpoint.RestorePoint] derives the same
// point from the start record, pending Effects and queued Completions.
//
// [NewBatch] fixes the records and their exact bytes before [Store.Append].
// Stores compare a retry through [Batch.Admit] against the occupied range
// as persisted, including each record's body. A [Batch] carries the writer's
// epoch and starting position once and derives all entry coordinates.
//
// A [ProgramRef] fixes whether the Program can declare Dispatcher Effects.
// A replacement Dispatcher preserves this contract. Adding or removing one
// changes the ProgramRef, including for recovery from a Checkpoint.
//
// Store.Append acknowledges every Step, whose Transition is the only record of
// the Effects it declares, before any of them is dispatched, and every
// settlement before another Step consumes it. NewDispatcherEffect declares each
// Effect with its EffectPolicy: whether recovery may repeat it under the same
// identity and which Start-grant capabilities it requires. The policy is
// committed with the Step and compared on replay, so no Dispatcher or middleware
// can change it; Config.DispatchMiddlewares observe and shape every dispatch but
// never policy.
//
// Results that arrive during an append share the next one, so a [Batch] can
// carry records of several Processes. The last Step of a Process that has
// nothing left to drain commits together with its [Exited].
//
// [Started] creates only the root. [Spawned] starts a child and settles
// the named child start Effect in one record. A rejected start produces
// [EffectSettled] instead. Use [Entry.Start] to follow both kinds of process.
// The child's input, budget and capabilities come from the declaring Step.
// The parent receives one message per child it starts: the child's [Exit], or a
// [StartRejection] if it could not start. A Step may signal or cancel a child whose
// start is undecided, even one it declares itself; the control applies once the
// start is decided.
// [ChildCanceled] applies a parent's cancellation and settles that Effect
// together. Its reason comes from the declaring Step. [ControlRequested]
// records Host controls only.
//
// A declaration inside one process has an [EffectPosition] (step/index).
// The position and the owning process determine its [EffectID]. Child
// starts and cancellations refer to a position in the parent. Checkpoints
// group unresolved Effects of reaped processes by process and Program.
// Inspection returns full identities in [EffectID.Compare] order.
//
// A Checkpoint materializes its prefix. Recovery starts from the newest one,
// re-executes only later Steps, and rejects code whose Transition differs from
// the log, so nondeterminism is detected only after that Checkpoint. Retained
// inputs, outputs, and unaddressed Signals must satisfy their Program's
// Descriptor before recovery acquires a writer Epoch. A Completion carries a
// definite outcome; an Unknown one stays pending until explicit resolution or a
// permitted replay under the same EffectID. For an unknown result, inspect
// [Settlement.Interruption] to distinguish a missing reply from explicit
// dispatcher evidence. Even JSON null is evidence when supplied by the
// dispatcher. Only a definite failure reports [Settlement.Failure].
//
// # Processes
//
// Start detaches from the request context once admitted. Retry with the same
// StartID and intent. Set StartRequest.RequireExisting when a prior acceptance
// is known and missing history must prevent a new execution. A duplicate Start
// never takes over another writer. Recover acquires a new writer Epoch.
// Run binds the operation to its context and releases its anonymous local
// writer before returning. An interrupted Run returns a
// WriterError carrying the durable recovery identity. Await re-checks its
// context before returning, so a concurrent completion cannot hide the caller's
// cancellation. Close cancels and joins local work without declaring pending
// Effects stopped.
//
// Process paths own ancestry. A child key is never reused within its parent's
// lifetime, because that would reuse Effect identities, so the set of started
// keys grows unless TreeLimits.MaxChildren bounds it. Naming a started or
// undecided child again is a contract violation of the Step; only a key whose
// StartRejection was consumed can be declared once more. When a parent finishes,
// unfinished descendants enter draining at that same log position, including
// on recovery. Already decided child outcomes survive. Exit and Result are
// published only after every descendant has exited and no Step, dispatch, or
// child start remains in flight, including after cancellation or failure. A
// terminated process does not wait for Host resolution: its Unknown Effects stay
// Unknown in its history, which Exit closes. An exited child leaves the tree when
// its parent consumes the Exit or terminates, whichever comes first. If the
// parent has already terminated, the child leaves at its own Exit. A Step's
// [Inbox] is an immutable snapshot of exactly the messages it was offered.
//
// # Signals and waits
//
// [NewSignal] fixes the Signal ID, optional wait address and payload together.
// Use [Signal.ID], [Signal.Wait] and [Signal.Payload] to inspect the message.
// Reusing the ID is idempotent only if the wait and canonical payload match.
// A checkpoint retains [SignalReceipt] after a message is consumed.
// Handle.Answer and Runtime.Answered confirm an answer by WaitKey and
// canonical payload, including an answer submitted under a custom SignalID.
// Handle.DeliverSignals still confirms only the exact original IDs.
//
// Yield declares a set of local waits in WaitKey order. Each key binds one
// question, answer schema and byte limit. Withdrawal stops admission but keeps
// the contract for reintroduction. A checkpoint retains it while the answer
// is in the inbox. After consumption the receipt alone prevents reuse. An
// answered key never reopens, so a new question needs a new key.
//
// # Observation
//
// A Runtime reads any tree in its Store by root, whichever Runtime writes it. A
// Handle acts on one process and awaits its result; it reads nothing.
// Runtime.Inspect projects the newest committed state and Runtime.Watch follows
// it. Runtime.Follow yields entries after an LSN and survives recovery, and
// Runtime.History reads the complete log for facts a Checkpoint no longer
// carries. Use Runtime.Fold for incremental reads from one Store and root,
// Log.Walk for an independent snapshot. Store.Load serves recovery and
// Store.Read serves history, each bounded by what it returns. Hosts own log
// retention.
// Config.Deltas is a separate best-effort stream that may drop increments but
// never changes committed results; keep its channel open until Close returns.
package run
