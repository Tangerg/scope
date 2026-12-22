// Package coordination compiles bounded coordination primitives into ordinary
// Programs, each with its own typed constructor.
//
// [CompileInputGate] opens one local Wait and returns its admitted answer.
// [CompileDeadline] is an operation that waits for one absolute instant.
// [CompileFirstSuccess] starts every candidate, selects the first acceptable
// result to arrive (ties within one input window follow declaration order),
// cancels the rest, and consumes every Exit before returning the winner.
package coordination
