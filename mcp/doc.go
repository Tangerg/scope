// Package mcp connects Scope to the Model Context Protocol
// (https://modelcontextprotocol.io/). [DiscoverTools] makes Scope tools of the
// tools of a server, and [Register] serves Scope tools. The protocol types come
// from github.com/Tangerg/go-sdk/mcp, a fork of the official SDK that keeps
// numbers exact and tells null from an absent value.
//
// # Remote tools
//
// A result with IsError is a [github.com/Tangerg/scope/core/tool.Failure] with
// the content of the result, and so is a request that was certainly not sent.
// After any other transport error the outcome of the call is unknown. A
// structured result must satisfy the output schema that the tool had when it
// was discovered.
//
// When a server asks for one form to be filled in, the call returns a
// [github.com/Tangerg/scope/core/tool.InputRequest], which only the same
// RemoteTool can continue. Any other request for input is an
// [ErrIncompleteResult]. For this the client must disable the automatic
// multi-round-trip of the SDK.
//
// # Served tools
//
// Invalid arguments and a Failure become a result with IsError. Any other
// error, and a panic, becomes a protocol error without details, whose cause a
// receiving middleware of the server can unwrap. A served tool cannot ask for
// input.
//
// # Content
//
// What Core cannot represent of an MCP content block goes under
// [ContentMetadataKey], and what MCP cannot represent of a Core block goes into
// _meta. A media reference is refused with [ErrMediaReference], because only
// the provider that issued it can resolve it.
package mcp
