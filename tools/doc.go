// Package tools is the module overview for Scope's ready-to-assemble tools. It
// declares no API of its own.
//
// The tool protocol, typed functions, and registry belong to core/tool. Every
// model-facing capability here implements core/tool.Tool, so a chat client, an
// Agent, or an MCP server consumes it through one contract. Each vendor of a
// web capability is a separate module.
//
// Each capability has a Tool tier that faces the model (JSON in and out, schema
// validation) and a backend tier that holds the domain logic, so a remote or
// sandboxed backend can answer a glob or grep in one round trip. There is no
// global registry, and every authority (filesystem root, shell, network client)
// is passed explicitly, never inferred from nil or the process environment.
//
// A backend error does not prove that a command or mutation had no effect, so
// tools that act on the outside keep their observations in core/tool.CallError
// and use core/tool.Failure only for a definite failure or refusal.
package tools
