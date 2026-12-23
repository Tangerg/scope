// Package interaction composes chat models, tools, and delegates into managed
// Programs with [Input] and [Output]. [Compile] freezes the configuration and
// exact child bindings into the Program's identity.
//
// # Calls
//
// Each Execution owns its conversation and decision progress; only the
// dispatcher holds executable models and tools. Every model request, including
// its advertised tools, is frozen in an Effect before external work starts,
// and a whole proposal is validated before any of its calls execute.
//
// Calls start in proposal order, each as soon as it may overlap with every
// earlier call still active. Delegates may overlap with one another and with
// the calls a [ConcurrentTool] declares concurrent; any other tool call
// executes alone. Results keep the proposal order even when calls complete out
// of order.
//
// A tool.InputRequest opens a local Wait under a fresh WaitKey, so a retried
// old answer cannot answer a new question. A delegate call starts a child and
// consumes its Exit. Completed discoveries advance tool visibility in
// transcript order, and every disclosed call still passes ordinary admission
// and authorization.
//
// # Outcomes
//
// A definite tool.Failure becomes model-visible feedback. Ordinary errors,
// invalid results, and panics stay Unknown because they cannot prove that no
// external work happened. The Host settles them through
// run.Handle.ResolveUnknownEffect with [SettleToolResult], [SettleModelResult],
// or [SettlePreparedContext], or ends the interaction with
// run.NewFailedSettlement. A rejected resolution leaves the Effect open for
// corrected evidence, and no resolution can declare previously observed model
// work unexecuted. An interrupted call is redispatched only when its Tool
// declares [tool.Definition.Effect]; every other one settles Unknown.
//
// # History
//
// The input, responses, results and steering of an interaction are facts of
// its [run.Log]. A dispatch records only how its conversation differs from
// what they establish, so the log holds each message once however many model
// calls repeat it, and a checkpoint does not retain these exchanges.
// [ProjectHistory] reads a complete log back into the conversations it holds,
// the calls it committed, their outcomes, and their usage. Project once per log
// and share the [HistoryProjection] across its readers.
package interaction
