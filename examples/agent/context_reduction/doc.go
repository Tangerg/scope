// Command context_reduction compares a deterministic context reduction with the
// unchanged context on 16-round report-reading tasks, using Interaction's
// ContextPreparer. Run go run ./examples/agent/context_reduction from the
// repository root.
//
// The policy replaces byte-identical successful Tool text of at least 1 KiB with
// a short reference to the first full output from the same Tool, leaving
// call/result pairs, unique outputs, and anything ambiguous intact. Paired
// trajectory evaluation requires no exact-answer degradation and at least 50%
// fewer serialized request bytes, and a recreated Runtime restores the reduced
// context without repeating tool calls. The local model proves the protocol and
// task contract, not live-model quality or provider charges.
package main
