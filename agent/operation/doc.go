// Package operation turns one external call into a Program, so a call composes
// wherever a child Program does: as a workflow stage, a planning action or
// sensor, a team worker or an interaction delegate. A strategy that needs I/O binds one of
// these instead of writing a Definition and a Dispatcher.
//
// [Compile] freezes the call's ports, [Safety] and required capabilities. The
// process performs its call once, as an Effect the log records before it runs.
// Success completes the process with the call's output. A definite failure
// fails it. Any other outcome stays Unknown until the Runtime replays the call
// under the same [Request] EffectID or a Host resolves it; a resolution that
// reports success supplies the output and must satisfy the output schema.
package operation
