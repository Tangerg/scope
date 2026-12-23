// Package managed offers a program as an MCP tool whose calls are durable runs.
// A tool that needs no durable run uses [mcp.Register].
//
// A call starts a run, or finds the run that an earlier call with the same
// [Grant] started, and waits until the run ends or asks a question. The client
// receives the question as a form, together with a token. It answers by calling
// the tool again with the same arguments, the filled form, and the token. The
// same answer can be sent again, and a different one is an error.
//
// This requires a client of protocol version 2026-07-28 that supports forms,
// and an answer schema that is a flat object of strings, booleans, integers,
// and numbers.
//
// Every replica that can read the store can report a run, but only the process
// that executes the run accepts a new answer. A call never takes over a run
// whose process has stopped, which needs [run.Runtime.Recover].
//
// A run that ends without an output is a tool error. Any other failure is a
// protocol error without its cause, which receiving middleware of the server
// can unwrap.
package managed
