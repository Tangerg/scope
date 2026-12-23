// Package run executes Programs and records what they do in append-only logs,
// one for each tree of processes.
//
// A [Build] identifies the code a Host runs. [Build.Bind] turns a [Definition]
// into a [Program], and a [Runtime] accepts only Programs of its own Build. A
// change of the Build, the Revision, the configuration, or a child Program
// changes the [ProgramRef].
//
// # Steps and Effects
//
// A Step is committed before any Effect it declares is dispatched, and an
// outcome before another Step receives it. One [Batch] can hold records of
// several processes.
//
// An Effect whose outcome is Unknown stays pending until a Host resolves it, or
// a permitted replay dispatches it again with the same [EffectID].
//
// # Recovery
//
// Recovery starts at the newest [Checkpoint], runs the later Steps again, and
// fails if a [Transition] differs from the log. A difference before that
// Checkpoint is not detected.
//
// Encode durable values with [encoding/json/v2]. The first version of that
// package ignores the encoding of a value that is not addressable and writes {}
// instead.
//
// # Processes
//
// When a process ends, its unfinished descendants end too; those that had ended
// keep their outcomes. A descendant with a TerminationGrace is asked to end, as
// by a cancellation, and its ancestors wait for it. [Exit] and [Result] appear
// only after every descendant has exited and no Step, dispatch, or child start
// is in flight.
//
// A process that has ended does not wait for a Host: its Unknown Effects stay
// Unknown. A child that has exited leaves the tree when its parent receives the
// Exit or ends.
//
// # Writers and readers
//
// One Runtime at a time writes a tree, and any Runtime with the same Store can
// read it. A [Handle] of another Runtime awaits results and confirms commands
// that were already admitted, but changes nothing. A Runtime learns that
// another one has taken over a tree when it next reads or appends to it; until
// then it answers from the state it last wrote. It keeps a tree in memory until
// the root exits.
//
// [Runtime.Inspect] and [Runtime.Watch] report the newest committed state.
// [Runtime.History], [Runtime.Follow], and [Runtime.Fold] read the whole log.
// How long to keep a log is up to the Host.
package run
