// Package managed publishes a compiled Scope Program as an MCP tool backed by an
// existing Runtime. A single ordinary tool uses mcp.Register instead and needs no
// run, writer, or continuation token.
//
// Register takes the tool's name, description, and input schema from the
// Program's descriptor. Authorize checks the authenticated principal on every
// round and grants the caller's stable scoped StartID; an MCP request ID, header,
// or meta field is not authorization. When the transport has no native session
// ID, the Host also grants a trusted dialog identity. Replicas serving one dialog
// share the resume key, the exact Program, and the durable start store, and
// rotating the key invalidates existing tokens.
//
// The tools require the SDK's 2026-07-28 per-request protocol and form
// capability. Each call waits for committed output or a confirmed external wait.
// A wait is published as one flat form of string, boolean, integer, or number
// fields; other schemas fail explicitly. The caller receives an encrypted token
// bound to the authorized start, session, Program, tool, and arguments, and
// answers go through Handle.Answer. Declining does not answer or cancel the
// tree; an exact replayed answer reconciles through its committed admission, and
// a conflicting one fails.
//
// A node without the writer can render committed state and reconcile an accepted
// answer, but a new answer must reach the owning writer; the adapter never starts
// another run or takes over a writer for a continuation. Logical termination is
// an MCP tool error, and transport, authorization, admission, and runtime
// failures are protocol errors. The client never sees why one happened; a
// receiving middleware of the server can unwrap its cause.
package managed
