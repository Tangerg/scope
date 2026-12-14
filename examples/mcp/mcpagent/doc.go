// Command mcpagent obtains its system prompt and search tool from an MCP server
// and runs them in a managed Interaction. Request metadata is bound at discovery
// because a durable call outlives the caller's context.
//
// Run from the repository root:
//
//	go run ./examples/mcp/mcpagent
//
// On Unix, the process-boundary tests build mcp/expert as a separate executable
// and verify refusal, cancellation, lost results, and reconnection without
// replay:
//
//	cd examples
//	go test -race -count=1 -run '^TestMCPProcessBoundary$' ./mcp/mcpagent
//
// The session, authorization guard, and model run inside Effects, so the Program
// needs no Revision and recovery never repeats an uncertain call. Cancellation
// notifies the peer without closing its session, and a lost outcome stays
// Unknown in the log; connection health supplies no receipt or replay authority.
package main
