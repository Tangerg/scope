// Package anthropic implements the Anthropic Messages wire protocol reused by
// native and compatible provider endpoints inside the models module.
//
// Config is the binding's only configuration source: an empty BaseURL selects
// the SDK production endpoint, and the process environment is never read.
// Construction validates and freezes the selected URL. The SDK does not reload
// environment credentials, endpoints, or headers: APIKey, Headers, and
// HTTPClient belong to this binding. A nil HTTPClient
// retains the SDK's response-header deadline without limiting a streaming body.
// The official binding uses the Anthropic v2 SDK's native API revision and
// bearer authentication. Sampling controls are not accepted by that API.
// [Dialect.Revision], [Dialect.APIKeyScheme], and [Dialect.SupportsSampling]
// bind independent wire, authentication, and capability facts explicitly;
// other headers cannot replace or add credentials. MessagesConfig.MaxRetries selects the SDK retry count.
//
// Constructors:
//
//   - [NewMessages] — native /v1/messages:
//     extended thinking blocks, tool_use with signature continuity,
//     citations, fine-grained tool-result content blocks,
//     cache_control.
//
// A successful stream begins with one message_start, opens each content block
// before its deltas, and ends with message_stop after all blocks close and a
// message_delta supplies the finish reason. Invalid event order or mismatched
// delta types fail with [corechat.ErrInvalidResponse]. Thinking and redacted
// blocks retain their identities through aggregation and history replay.
//
// [Dialect.NativeToolDiscovery] enables hosted BM25 search and client search
// references. Hosted blocks are replayed in their original order, including
// a result that loads a deferred function before its first call. Client
// results return references paired with the original tool call. Other server
// tools, unrepresentable content, and pause_turn return [errors.ErrUnsupported].
// Previously emitted deltas remain observable after that error.
//
// Document citations resolve document_index against the exact request projection,
// including documents in tool results. The response title and file_id cannot
// replace a request source. URL sources retain their URI; inline sources retain
// Media.ID when supplied, otherwise their byte digest supplies a stable URI.
// Response IDs are not required to identify those documents. This binding does
// not expose the per-document citations.enabled request control.
//
// Native output schemas must be enforceable without weakening their domain
// constraints. Unconstrained JSON, open objects, numeric bounds, recursive
// schemas, and other unsupported native features fail before Call, Stream, or
// CountInputTokens dispatch with chat.ErrUnsupportedOutputFormat. Descriptions
// never replace validation constraints; optional properties remain optional.
//
// Provider packages exposing an Anthropic-compatible endpoint reuse the
// Messages protocol through [NewMessages] and select one typed
// [Dialect]. Application code continues to use the provider's own chat type.
//
// [Messages.CountInputTokens] exposes the provider-specific complete-request
// token endpoint. The Messages text-counter binding serves isolated text workflows.
//
// [Messages.ListModels] follows the SDK's native model pagination using this
// binding. Count and total response-byte budgets are explicit per operation;
// the context owns the deadline. A partial scan never returns successful IDs.
// Catalog enrichment and model selection remain consumer policy.
//
// Anthropic's Message Batches API (~50% pricing, up to 24h
// asynchronous) doesn't fit core/chat's synchronous request/response shape and
// is not exposed.
//
// Model id constants aren't exported — anthropic-sdk-go owns them
// ([anthropicsdk.ModelClaudeOpus5], [anthropicsdk.ModelClaudeSonnet5],
// [anthropicsdk.ModelClaudeFable5], etc.). Import the SDK directly
// when you need them.
// Token counts and HTTP error envelopes are bounded by Core's
// httpguard.DefaultMaxJSONResponseBytes before SDK decoding. Successful SSE
// receives the same budget per wire event, including framing and comments,
// without limiting the lifetime of the stream. Model discovery keeps its
// caller-supplied aggregate budget across pages.
// Local output-schema references use URI-fragment JSON Pointer semantics;
// escaping cannot change the provider's unsupported-recursion constraint.
package anthropic
