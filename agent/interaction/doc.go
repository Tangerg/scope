// Package interaction composes chat models, tools, and delegates into managed
// Programs with [Input] and [Output]. [Compile] freezes the configuration and
// exact child bindings into the Program identity through the Runtime's Compiler.
//
// # Calls
//
// Each Execution owns its conversation and decision progress; only the
// dispatcher holds executable models and tools. Every model request, including
// its advertised tools, is frozen in an Effect before external work starts, and a
// whole proposal is validated before any of its calls execute. Tools and
// delegates keep their results in proposal order even when they complete out of
// order. Decorators read the enclosing dispatch with [ModelInvocationFromContext]
// and [ToolInvocationFromContext]. Use [DecodeDispatchIntent] to identify the
// committed operation. [DecodeModelSettlement], [DecodeToolSettlement], and
// [DecodePreparationReceipts] return its evidence, including auxiliary usage.
// A resolution cannot declare previously observed model work unexecuted.
// Streaming deltas (ModelResponseDelta and ToolProgressDelta, told apart
// by ParseDelta) never establish results.
//
// A tool call's first EffectID identifies it across continuations, and every
// attempt receives an opaque tool.IdempotencyKey derived from it, also available
// as [ToolInvocation.IdempotencyKey] for reconciliation. A tool.InputRequest
// opens a local Wait under a fresh WaitKey, so a retried old answer cannot answer
// a new question; [PendingToolInputs] lists the open waits from a
// run.TreeInspection. Delegate calls start a child and consume its Exit.
//
// [ToolSetConfig.Entries] fixes the tool bindings and their loading policy, and
// [DiscoveryConfig] selects native or portable search. Completed discoveries
// advance visibility in transcript order, and every disclosed call still passes
// ordinary admission and authorization.
//
// # Outcomes
//
// A definite tool.Failure becomes model-visible feedback. Ordinary errors,
// invalid results, and panics stay Unknown because they cannot prove that no
// external work happened; the Host settles them through
// run.Handle.ResolveUnknownEffect with [SettleToolResult], [SettleModelResult],
// or [SettlePreparedContext], or ends the interaction with
// run.NewFailedSettlement. A rejected resolution leaves the Effect open for
// corrected evidence. An interrupted call is redispatched only when its Tool
// declares [tool.Definition.Effect]; every other one settles Unknown.
//
// A preparer can return an invocation.Failure to declare the outcome of
// the whole preparation. A definite failure joined with an independent
// transport error leaves the attempt Unknown.
//
// Set [Config.Output] with [TypedOutput] to bind a decoder and request format
// across preparations and retries. Its decoder runs in replayed Steps before
// [CompletionValidator]. A change to decoding behavior requires a new Revision
// even when the format sent to the model stays the same. Only a configured
// CompletionValidator retains delegate artifacts beyond their round.
//
// # Steering and context
//
// [NewSteerSignal] applies unaddressed steering at the next safe boundary,
// before the next model request, without canceling work in flight.
// [ContextPolicy], [CompletionValidator], and the [ContextPreparer] trigger run in
// replayed Steps; context work that needs I/O runs as the preparer's own Effect.
// [ContextInvocation.Request] builds its tool list from the bound program and
// retained disclosures. A one-time request can omit a portable discovery
// exchange without losing its retained tools. Superseded preparations never
// contribute to the next offer. Return an empty [PreparedContext] to keep the
// checked conversation. A replacement must include at least one message.
//
// # History
//
// The input, responses, results and steering of an interaction are facts of its
// [run.Log]. A dispatch records only how its conversation differs from what they
// establish, so the log holds each message once however many model calls repeat
// it. [ModelInvocation.Request] returns the whole request while the call runs.
//
// [ProjectHistory] reads a complete log back into the request of every model
// call, the settled tool rounds, transcripts and attributions. Project once per
// log and share the [HistoryProjection] across its readers. A checkpoint does
// not retain these exchanges. The projection trusts the log; use
// run.Runtime.Restorable to prove that a program wrote it.
package interaction
