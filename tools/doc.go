// Package tools documents the ready-made tools in the packages below it. Each
// implements [github.com/Tangerg/scope/core/tool.Tool] on top of a backend
// interface, which a remote or sandboxed backend can implement as well. A tool
// receives every authority it has, such as a directory, a shell, or an HTTP
// client, from its caller, and takes none from the environment.
//
// When a call that can have effects fails, its error carries what was observed
// as a [github.com/Tangerg/scope/core/tool.CallError].
package tools
