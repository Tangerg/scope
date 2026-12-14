// Command expert serves an offline research corpus over MCP stdio using only the
// native MCP SDK; it imports no Scope packages. The mcpagent tests build it and
// connect over pipes. The query "wait" blocks until cancellation and
// "disconnect" exits after accepting a search, as deterministic fault cuts, and
// the expert://status resource reports the process ID and call and cancellation
// counts.
package main
