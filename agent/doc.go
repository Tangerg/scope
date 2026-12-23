// Package agent is the module overview for durable agent execution. It declares
// no API of its own. Package run is the kernel, and every strategy is a sibling
// package that compiles its declarations into a run.Program.
//
// Every strategy owns only its business progress. The Runtime owns scheduling,
// persistence, admission, cancellation, mailbox delivery, and reaping, and a
// child's Exit is the only proof that its subtree has drained. A strategy rejects
// a message that answers no outstanding identity, and leaves a Signal that names
// no Wait queued until it has a use for it.
//
// # Where to extend
//
// A Program is the unit of composition: any strategy starts any other as a
// child through a run.ChildBinding, so a new behavior is first a composition of
// existing Programs and only then a new Definition.
//
// Every seam has a retention and a placement. A Step runs inside the
// deterministic Execution, is replayed on recovery, and must be bounded and free
// of I/O; an Effect is external work whose result is recorded and which is
// dispatched again only as its Step's replay policy permits.
//
//   - To change one model request (temporary instructions, redaction, routing,
//     caching), decorate the model with chat.Wrap. It runs inside the model
//     Effect: request edits are transient, and the returned response is
//     recorded.
//   - For approval, audit, offloading large results, or per-tool policy,
//     decorate the Tool with tool.Wrap. It runs inside the tool Effect.
//   - To give a Tool you do not own a scheduling declaration, wrap it in a Tool
//     that implements the declaration and Unwrap() tool.Tool; NewToolSet reads
//     every declaration once, through tool.As.
//   - For deterministic history trimming, set interaction.ContextPolicy. It runs
//     in the Step, and its result is written back.
//   - For compaction that needs I/O, such as a summary or a memory write, set
//     interaction.ContextPreparer, which works in an Effect of its own, and
//     interaction.PreparationTrigger, which selects its calls in the Step.
//     Context for one model call only goes in the request it prepares.
//   - To accept or reject a final answer, set interaction.CompletionValidator.
//     It runs in the Step.
//   - To add an external call to a workflow, plan or team, bind an operation.
//   - To bound how long a child may run, set run.ChildBinding.Timeout. To retry
//     it, race it, or fall back to another, compose workflow Stages.
//   - For tracing, metrics, call identity, or rate limiting across every Effect,
//     register run.Config.DispatchMiddlewares.
//   - To decorate persistence, wrap the run.Store given to run.New.
//
// # Rules
//
//   - A context parameter means the call may block or run unbounded: I/O inside
//     Effects, unbounded search such as planning.Planner, and the kernel's entry
//     points run.Execution.Step and run.Definition.Restore. A callback whose cost
//     its arguments bound, such as a predicate, reducer, validator, policy, or
//     projection, takes none and must be deterministic and side-effect-free, so
//     replay reproduces its committed result. Strategies honor cancellation
//     between their own units of work.
//   - The Step side never holds an executable, only frozen values taken from one,
//     such as a tool.Contract.
//   - Values are decorated before they reach Scope, in one shape: func(next X) X,
//     composed outermost-first with nil entries skipped.
//   - A decorator that implements a declaration overrides the inner one, as an
//     embedding type overrides a promoted method, and the Step that declares an
//     Effect owns its replay policy; nothing at dispatch time can change either.
//   - A Program's Revision names the Step-side callbacks it replays, and every
//     strategy requires one exactly when such callbacks are configured.
//     Declarative configuration and the presence of a Dispatcher determine
//     the binding contract. Replacing an existing Dispatcher or middleware
//     preserves the declaration.
package agent
