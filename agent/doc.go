// Package agent documents the rules the agent packages share.
//
// Package [github.com/Tangerg/scope/agent/run] is the kernel. The packages next
// to it compile a configuration into a run.Program, and any Program can start
// any other as a child through a run.ChildBinding.
//
// # Steps and Effects
//
// A Step decides what a process does next. Recovery replays it, so a callback
// it runs is deterministic, bounded, free of side effects, and safe for
// concurrent use, and it neither changes nor keeps its arguments. Such a
// callback takes no context. planning.Planner takes one because its arguments
// do not bound its search.
//
// An Effect does external work. The log records its result, and the Effect runs
// again only as the replay policy its Step declared permits.
//
// A Revision names the behavior of the callbacks Steps run. It is required
// exactly when there are any. What runs in an Effect is not part of it.
//
// A Signal that names no Wait stays queued until the Program has a use for it.
//
// # Where to extend
//
//   - To make an external call, bind a Program of package operation.
//   - To change a model request or response, wrap the model with chat.Wrap. The
//     log records the changed response but not the changed request.
//   - To approve, audit, or limit tool calls, wrap the Tool with tool.Wrap.
//   - To shorten a conversation, set interaction.ContextPolicy, or
//     interaction.ContextPreparer when that needs external work.
//   - To accept or reject a final answer, set interaction.CompletionValidator.
//   - To retry, race, or fall back, compose workflow Stages. To bound the time
//     of a child, set run.ChildBinding.Timeout.
//   - To observe or limit every Effect, set run.Config.DispatchMiddlewares.
//   - To observe or change persistence, wrap the run.Store.
package agent
