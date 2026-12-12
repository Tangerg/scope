// Package interaction composes chat models, tools, and delegates into managed
// Programs with [Input] and [Output]. [Compile] requires the Runtime's immutable
// Compiler and explicit configuration, with a Revision exactly when Step-side
// callbacks are configured. The Compiler freezes configuration and exact child
// bindings into the Program identity.
//
// Each Execution owns its conversation and decision progress. Its definition
// retains immutable tool declarations, validators, and classifiers; only the
// dispatcher holds executable models and tools. Every model request, including
// its advertised tools, is frozen in an Effect before external work starts.
// Model and Tool decorators can inspect the enclosing dispatch through
// [ModelInvocationFromContext] and [ToolInvocationFromContext]. These values
// identify the enclosing Effect even when a callback makes auxiliary calls.
// [ModelCallFromEffect] and [ToolCallFromEffect] decode committed intent;
// [ModelSettlementFromRecord] and [ToolSettlementFromRecord] decode its settlement.
// Transient streaming deltas do not establish durable results. A model call
// publishes ModelResponseDelta values and a tool call publishes the progress its
// Tool reports as ToolProgressDelta values; ParseDelta tells them apart.
//
// Ordinary tool calls are direct dispatcher Effects. Their first EffectID is
// the logical reference across continuation Effects and result projections.
// Every attempt receives an opaque tool.IdempotencyKey digested from it, so
// external systems can deduplicate replayed work without learning process
// structure. [ToolInvocation.IdempotencyKey] gives Hosts the same key when they
// reconcile an Unknown call.
// A tool.InputRequest opens a local Wait; each later question receives a new
// WaitKey so an old answer retry cannot answer a new question. [PendingToolInputs]
// lists those waits from a run.TreeInspection, their only record. The process and WaitKey own
// answer routing; tool call names and model call IDs do not.
//
// Delegate calls start a child and consume the child's Exit. An Exit establishes
// that no work in the entire subtree remains in flight; a terminated child's
// Unknown external outcomes stay in the log instead of delaying it. Delegates
// and tools retain results in model proposal order even when they complete out
// of order. Tool concurrency and resource classification bound admission;
// completed siblings need not wait for unrelated tools before freeing a slot.
// A whole proposal is validated before any of its calls execute.
//
// [ToolSetConfig.Entries] fixes the tool bindings and their loading policy.
// [DiscoveryConfig] selects a native search protocol or supplies a portable
// searcher. Completed discoveries advance visibility in transcript order.
// Hosted results can disclose a binding before it is called in the same
// response. A [DiscoveryTool] contributes its result after its call settles.
// Every disclosed call still passes ordinary tool admission and authorization.
//
// A definite tool.Failure becomes model-visible feedback. Ordinary errors,
// invalid external results, and panics remain Unknown because they cannot prove
// that external work did not happen. Hosts investigate and submit a settlement
// through run.Handle.ResolveUnknownEffect. [SettleToolResult], [SettleModelResult],
// and [SettlePreparedContext] construct outcomes for the original request.
// The Runtime validates a resolution before recording it. A rejected resolution
// leaves the same Effect available for corrected evidence.
// A settlement from run.NewFailedSettlement instead ends the interaction with
// the host's own Failure, classification included, which its Termination reports.
// Tool recovery accepts the complete tool.Result, including an input request
// whose external receipt was lost before its question reached the Log.
// An interrupted call is redispatched only when its Tool declares
// [tool.Definition.Effect]; every other interrupted call settles Unknown.
// Runtime failures are recorded separately from opaque dispatcher outcomes.
//
// [NewSteerSignal] accepts unaddressed steering at a safe conversation boundary.
// Steering received during model or tool work applies before the next model
// request; it neither cancels that work nor answers a tool's addressed Wait.
// [ContextPolicy], [CompletionValidator] and the [ContextPreparer] trigger run in
// discardable, replayed Steps: they take no context and must be deterministic,
// bounded and side-effect-free. Context processing that needs I/O runs as the
// preparer's own Effect, only when its trigger holds. Models and Tools are
// decorated before they are configured, with chat.Wrap and tool.Wrap; the agent
// module overview maps every extension seam and when each one runs.
//
// [HistoryProjection] reads settled tool rounds and delegate attributions from
// the complete history that run.Runtime.History reads, because a checkpoint does
// not keep settled rounds. It owns no acknowledgment, execution, persistence, or
// retry policy.
package interaction
