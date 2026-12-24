// Package interaction runs the loop in which a model answers or calls tools and
// delegates. [Compile] turns a [Config] into a Program from [Input] to
// [Output].
//
// # Calls
//
// The calls of a model response are all validated before the first one starts.
// They start in the order the model made them, each as soon as it may overlap
// with every earlier call that is still active. Delegates overlap with one
// another and with the calls a [ConcurrentTool] allows to overlap; any other
// call runs alone. Results keep the order of the calls.
//
// A tool.InputRequest opens a Wait. Every question has its own WaitKey, so a
// late answer never reaches a newer question.
//
// # Outcomes
//
// A tool.Failure goes back to the model. A model call or a context preparation
// ends the Interaction if its error is an [invocation.Failure] that proves that
// it did not succeed. Any other error, an invalid result, or a panic leaves the
// Effect Unknown, because the work may have happened. A Host resolves it through
// run.Handle.ResolveUnknownEffect with [SettleToolResult], [SettleModelResult],
// or [SettlePreparedContext], or ends the Interaction with
// run.NewFailedSettlement. A model call that was observed to run cannot be
// resolved as not executed. An interrupted tool call runs again only if the
// Tool declares [tool.Definition.Effect].
//
// # History
//
// [ProjectHistory] reads the conversations, calls, outcomes, and usage back
// from a complete [run.Log]. The log holds each message once, however many
// model calls repeat it, so a Checkpoint does not contain the exchanges before
// it.
package interaction
