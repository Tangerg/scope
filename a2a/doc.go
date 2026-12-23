// Package a2a integrates the Agent-to-Agent protocol through a2a-go/v2.
//
// [OpenToolSet] resolves remote AgentCards and returns a [ToolSet] that owns the
// opened clients; the client speaks the JSON-RPC and HTTP+JSON transports a card
// advertises. [NewHTTPHandler] serves an [Agent] over JSON-RPC at its card's path
// and the well-known AgentCard endpoint. The Host supplies the task store and
// owns retention. Hosts managing tasks directly use [Endpoint.Resolve] and
// [Endpoint.Connect] and persist the selected AgentInterface with each task.
//
// The SDK owns task state, history, artifacts, and cancellation. Agent.Run
// receives only the current message; retained history is not implicit context. A
// continuation updates the existing task rather than replacing it.
//
// An input-required remote task becomes a tool.InputRequest bound to the original
// task, context, and tool binding. Ordinary continuations need a non-empty text
// answer; an external wait names itself in [WaitMetadataKey] and declares an
// exact JSON Schema. Authentication requests need explicit Host handling. A saved
// InputRequest resumes in a later ToolSet only under the same
// [Endpoint.ContinuationIdentity]; any change of authority rejects the
// continuation before dispatch. Ordinary task output rejects structured, binary,
// and URI parts.
package a2a
