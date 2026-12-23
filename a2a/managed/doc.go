// Package managed serves a Scope run as an A2A task. StartID derives the root
// identity, the committed log supplies status, artifacts, and pending questions,
// and reading or reconnecting never acquires a writer. Hosts supply
// authentication and resource authority; protocol tokens and message or context
// IDs are not credentials. If the first commit is unacknowledged, retry with the
// same message and context IDs and the same input; different input conflicts.
//
// SendMessage accepts one plain text part or JSON carried losslessly as text or
// raw bytes; SDK Data values with numbers, files, and lossy multi-part
// conversions are rejected before work starts. [Config.Card] owns output
// encoding.
//
// An input-required status lists every pending question with its wait and schema.
// Reply to the task and context with the chosen wait as [a2a.WaitMetadataKey] in
// the message metadata; repeating a consumed answer reconciles through its
// committed admission, even after the original writer exits. CancelTask requests
// termination, and only an acknowledged terminal status proves the run stopped.
// Task enumeration, message history, push notifications, and extended cards are
// not provided.
package managed
