// Package managed serves durable runs as A2A tasks.
//
// A task is a view of the log of its run, and the handler keeps no other state.
// Every replica that can read the log can report a task and accept messages for
// it. The handler never takes over a run whose process has stopped, which needs
// [run.Runtime.Recover].
//
// A message without a task ID starts a run, which its message ID, its context
// ID, and the authority of the caller identify. A client that receives no
// response can therefore send the same message again. Another input under the
// same IDs is an error.
//
// A run that waits for input makes the task input-required, and the task lists
// all open questions under [PendingKey]. A reply names the wait that it answers
// under [a2a.WaitMetadataKey], and a client can send it again too.
//
// CancelTask asks the run to stop. The run has stopped only if the status of
// the task is terminal.
//
// A message has one part, which is plain text or JSON as text or raw bytes. A
// data part must not contain numbers. The handler does not list tasks and has
// no message history, push notifications, or extended card.
package managed
