// Package mcp adapts Scope tools and prompts to the Model Context Protocol
// (https://modelcontextprotocol.io/). Protocol types come from the
// Scope-maintained SDK fork github.com/Tangerg/go-sdk/mcp, which keeps exact
// numbers and distinguishes explicit null from absence.
//
// # Remote tools
//
// A transport refusal known to precede the write gives a definite failed
// outcome with a private diagnostic. An interrupted exchange whose delivery
// cannot be established remains an ordinary error.
//
// A remote IsError result becomes a [tool.Failure] of kind
// [tool.FailureKindFailed] carrying the reported output, even when empty.
// The remote result supplies no private cause. MCP cannot express refusal,
// so that kind does not imply execution began. Structured results are
// validated against the output schema frozen at discovery. With the SDK's
// automatic multi-round-trip disabled, a single form elicitation becomes a
// tool.InputRequest whose answer returns through the same binding; other input
// kinds return [ErrIncompleteResult]. Reconnecting requires explicit
// reconciliation.
//
// # Served tools
//
// [Register] serves Scope tools and projects a Failure back into an IsError
// result. Invalid arguments stay model-visible results, while validation
// defects, unknown outcomes, authorization errors, and panics become generic
// protocol errors whose cause only a receiving middleware of the server can
// unwrap. Register does not drive tool.InputRequest checkpoints: a native handler
// that needs input uses the SDK's multi-round-trip protocol and protects any
// RequestState it sends. A call the client asked to observe carries a progress
// reporter for tool.ReportProgress.
//
// # Content
//
// Tool results and prompts share one content codec. MCP annotations and resource
// provenance that Core cannot hold go under [ContentMetadataKey], and Core
// metadata, citations, and media details that MCP cannot hold travel in _meta as
// JSON. A Core media reference is valid only with its issuing provider, so
// serving one fails with [ErrMediaReference]. Image and audio content require a
// declared media type, an empty inline resource returns
// [ErrEmptyEmbeddedResource], and other malformed content is rejected.
package mcp
