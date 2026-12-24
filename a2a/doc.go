// Package a2a connects Scope to the Agent2Agent protocol through a2a-go.
// [OpenToolSet] makes tools of remote agents, and [NewHTTPHandler] serves an
// [Agent]. Both exchange plain text.
//
// A request to a remote agent that was certainly not sent is a
// [github.com/Tangerg/scope/core/tool.Failure]. After any other error of the
// request the outcome of the call is unknown.
//
// A remote task that requires input becomes a
// [github.com/Tangerg/scope/core/tool.InputRequest], whose answer continues the
// same task. The question and its non-empty answer are plain text, unless the
// question declares a schema under [AnswerSchemaMetadataKey]. An InputRequest
// saved by one [ToolSet] can be answered through another only if
// [Endpoint.ContinuationIdentity] is set and the endpoint has not changed.
package a2a
