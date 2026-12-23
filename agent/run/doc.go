// Package run executes deterministic Programs against an append-only tree log.
//
// A [Build] identifies the code a Host runs. Strategy packages compile their
// declarations under a Build, and [Build.Bind] binds a custom [Definition];
// both yield a [Program] without a [Runtime]. A Runtime accepts only Programs
// of its own Build. Changing the Build, Revision, a declaration, or a child
// reference changes the [ProgramRef].
//
// # Steps and Effects
//
// The [Store] acknowledges every Step before any Effect it declares is
// dispatched, and every settlement before another Step consumes it. Results
// that arrive during an append share the next one, so a [Batch] can carry
// records of several processes, and the last Step of a process with nothing
// left to drain commits together with its [Exited].
//
// An unknown outcome stays pending until a Host resolves it or a permitted
// replay repeats the Effect under the same [EffectID].
//
// # Recovery
//
// Recovery starts from the newest [Checkpoint], re-executes only later Steps,
// and rejects code whose [Transition] differs from the log. Nondeterminism
// before that Checkpoint is therefore never detected.
//
// Use [encoding/json/v2] to transport durable values: payload numbers and
// record coordinates keep their exact representation inside its encoder.
//
// # Processes
//
// A process path owns its ancestry. When a parent finishes, its unfinished
// descendants drain from that same log position, including on recovery, and
// outcomes already decided for its children survive. A descendant whose Program
// declares a TerminationGrace is asked to end instead, as it is by a
// cancellation, and its ancestors drain until it has. [Exit] and [Result] appear
// only after every descendant has exited and no Step, dispatch, or child start
// is in flight, including after cancellation or failure.
//
// A terminated process does not wait for a Host: its unknown Effects stay
// unknown in the history its Exit closes. An exited child leaves the tree when
// its parent consumes the Exit or terminates, or at its own Exit if the parent
// has already terminated.
//
// # Writers and readers
//
// One Runtime writes a tree at a time and any Runtime over the same Store reads
// it. Only the writer admits a command, so a [Handle] in another Runtime awaits
// results and confirms what was already admitted, but changes nothing. A Runtime
// learns that another one took a tree over when it next reads or appends to it;
// until then it answers commands from the state it last wrote. A Runtime keeps a
// tree in memory until its root exits. After that its own Handles read the log
// too, so there is nothing to release.
//
// [Runtime.Inspect] and [Runtime.Watch] report the newest committed state.
// [Runtime.History], [Runtime.Follow] and [Runtime.Fold] read the entries a
// Checkpoint no longer carries. Hosts own log retention.
package run
