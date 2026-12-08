// Package examples contains runnable demonstrations, with no supported API.
// Examples may import Scope modules; Scope modules must not import examples.
//
// Command chat uses only Core for an ordinary structured call. Command
// agent/direct_vs_managed contrasts ordinary calls with an Interaction under
// a Runtime, whose explicit MemoryStore lasts only for that instance.
// Both are offline consumers; Agent is absent from chat's dependency closure.
//
// Command agent/reconciliation restores an Interaction with an uncertain remote
// write and investigates its receipt through the public settlement APIs. It
// includes confirmed success, confirmed rejection, missing receipts, and query
// failure. With GOWORK=off, it consumes the published versions in this module's
// go.mod, without local replacements or a separate consumer manifest.
// Run MODULE=examples scripts/check.sh isolate from the repository root for
// module hygiene and every consumer's behavior against those dependencies.
//
// Commands agent/autonomous, agent/workflow, agent/workflow_patterns,
// agent/evaluator_optimizer, agent/orchestrator_workers and agent/composition
// demonstrate Interaction, Workflow, Planning and cross-Strategy composition
// with deterministic local models; each package comment names its pattern.
// Command agent/native_tool_search runs an Anthropic hosted or OpenAI client
// search to a local tool result and the model's continuation.
// Command agent/persistent_session resumes a PostgreSQL conversation in a
// fresh process and reads the first original message by cursor.
//
// Command rag/citations takes a named source through ETL, indexes its stable
// chunks and queries two in-memory indexes with one encoding. A query rewrite,
// Decision relevance filter, and reranker prepare bounded evidence. The
// surviving marker resolves to the original source revision. An unsupported
// question returns before generation.
//
// Command agent/context_reduction compares a deterministic duplicate-output
// policy with unchanged context using paired eval/trajectory task evidence.
// Its fixed quality and context-size gates include restoration without replay.
// The Go requirement lives in go.mod; the workspace selects its toolchain in
// go.work. For PostgreSQL transactions and independent-process crash recovery,
// run scripts/check-postgres.sh for append-log conformance, writer fencing,
// and crash recovery in an isolated Docker database. These examples do not
// replace that proof.
// Command mcp/expert is an independent native-SDK stdio peer. The mcp/mcpagent
// checks compose it with the existing process backend, authorization Guard,
// and managed Interaction to verify refusal, cancellation, lost results, and
// reconnect/restore without replay. They run offline against workspace and
// published dependencies, without introducing another execution lifecycle.
package examples
