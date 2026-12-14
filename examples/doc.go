// Package examples contains runnable demonstrations and no supported API.
// Examples may import Scope modules; Scope modules never import examples. Every
// command runs offline with deterministic models, and its package comment states
// what it demonstrates and how to run it.
//
//   - chat: an ordinary structured call using only Core.
//   - agent/direct_vs_managed: ordinary calls contrasted with an Interaction
//     under a Runtime.
//   - agent/reconciliation: settling an uncertain remote write after recovery.
//   - agent/autonomous, agent/workflow, agent/workflow_patterns,
//     agent/evaluator_optimizer, agent/orchestrator_workers, agent/composition:
//     Interaction, Workflow, Planning, and cross-strategy composition.
//   - agent/native_tool_search: Anthropic hosted and OpenAI client tool search.
//   - agent/persistent_session: resuming a PostgreSQL conversation in a fresh
//     process.
//   - agent/context_reduction: a measured context-reduction policy.
//   - rag/citations: revision-bound citations from ETL through retrieval.
//   - mcp/mcpbridge, mcp/mcpagent, mcp/expert: serving and consuming MCP tools,
//     including across a process boundary.
//
// With GOWORK=off the module consumes the published versions in its go.mod, and
// MODULE=examples scripts/check.sh isolate checks every consumer against them.
package examples
