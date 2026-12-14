// Package tools is the module overview for Scope's ready-to-assemble tools. It
// declares no API of its own; every capability lives in a subpackage.
//
// The tool protocol, typed functions, and registry belong to core/tool. Every
// model-facing capability here implements core/tool.Tool, so a chat client, an
// Agent, or an MCP server consumes it through one contract.
//
//   - shell: run a command and capture its output.
//   - process: own a local command's lifetime and Unix process-group cleanup.
//   - content: preserve arbitrary response bytes as UTF-8 or explicit base64.
//   - fs: read, write, edit, apply_patch, glob, and grep inside an explicitly
//     supplied directory authority.
//   - textread: read text with line numbering and limits.
//   - httpreq: issue an HTTP request against an explicit allowlist.
//   - web: the neutral Searcher and Fetcher interfaces plus the search and fetch
//     tools; each vendor is a separate tools/web/<vendor> module.
//
// Agent Skills adapters live in [github.com/Tangerg/scope/tools/skills].
//
// Each capability has a Tool tier that faces the model (JSON in and out, schema
// validation) and a backend tier that holds the domain logic, so a remote or
// sandboxed backend can answer a glob or grep in one round trip. There is no
// global registry, and every authority (filesystem root, shell, network client)
// is passed explicitly, never inferred from nil or the process environment.
//
// Filesystem reads declare no conflict under
// [github.com/Tangerg/scope/agent/interaction.ConcurrentTool], and mutations do
// not declare safe overlap; backends still synchronize direct calls. A backend
// error does not prove that a command or mutation had no effect, so shell,
// filesystem, and HTTP tools keep their observations in core/tool.CallError;
// definite failure and refusal use core/tool.Failure, and fs.ErrMutationRejected
// identifies a rejection before any mutation.
package tools
