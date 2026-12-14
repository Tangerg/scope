// Package anthropic implements the Anthropic Messages wire protocol for
// Anthropic and for compatible provider endpoints.
//
// [NewMessages] binds /v1/messages with extended thinking, tool use with
// signature continuity, citations, structured tool-result content, and
// cache_control. A compatible provider reuses it with one typed [Dialect], whose
// Revision, APIKeyScheme, and SupportsSampling fields declare its wire revision,
// authentication, and sampling support. Model IDs are anthropic-sdk-go constants
// such as [anthropicsdk.ModelClaudeOpus5].
//
// MessagesConfig is the only configuration source; the process environment is
// never read. An empty BaseURL selects the SDK production endpoint, and APIKey is
// the only credential. MessagesConfig.MaxRetries selects the SDK retry count.
//
// [Messages.CountInputTokens] counts a complete request with the provider's
// endpoint, and [Messages.ListModels] pages model IDs within caller-supplied
// budgets, completely or not at all. Message Batches do not fit Core's
// synchronous chat contract and are not exposed.
//
// # Responses
//
// A stream must open with message_start, open each content block before its
// deltas, and end with message_stop after a message_delta supplies the finish
// reason; any other order fails with [corechat.ErrInvalidResponse]. Thinking and
// redacted blocks keep their identities through aggregation and replay. With
// [Dialect.NativeToolDiscovery], hosted BM25 search blocks replay in their
// original order; other server tools, unrepresentable content, and pause_turn
// return [errors.ErrUnsupported] after the deltas already emitted. Document
// citations resolve against the exact request projection, including documents
// inside tool results. Token counts, error envelopes, and each SSE event are
// bounded by httpguard.DefaultMaxJSONResponseBytes.
//
// Native output schemas must be enforceable as written: unconstrained JSON, open
// objects, numeric bounds, recursion, and other unsupported features fail before
// dispatch with chat.ErrUnsupportedOutputFormat.
package anthropic
