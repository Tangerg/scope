// Package bedrock wraps AWS Bedrock Runtime.
//
// Bedrock is a model-aggregation gateway — a single endpoint that
// fronts foundation models from Anthropic, Meta, Mistral, Amazon
// Titan / Nova, Cohere, AI21, Stability and others. [NewChat]
// uses the ConverseStream API which speaks a
// provider-agnostic message shape; [NewEmbeddingModel] targets the native
// InvokeModel contracts for Titan Text Embeddings V1/V2 and Cohere Embed
// V3/V4. Provider-only embedding controls use [EmbeddingRequestOptions] under
// [EmbeddingRequestExtensionKey].
//
// Model selection is via the upstream model id (e.g.
// "anthropic.claude-3-5-sonnet-20241022-v2:0",
// "amazon.titan-embed-text-v2:0", "meta.llama3-1-70b-instruct-v1:0",
// "us.anthropic.claude-sonnet-4-20250514-v1:0"). Bedrock supports
// regional and cross-region inference-profile IDs.
//
// Without explicit Credentials, AWS auth follows the SDK's ambient credential
// and Bedrock bearer configuration. Explicit Credentials binds SigV4 to that
// identity and excludes ambient bearer tokens.
// The SDK owns regional endpoint resolution. Explicit endpoints, including
// AWS environment configuration, also bind the HTTP origin. Redirects are
// refused because they can change the destination or signed operation; the
// host's client and its resolved transport timeouts remain unchanged.
//
// Call aggregates Stream through Core's ResponseAccumulator; both methods share
// transport, parsing, cancellation, and terminal errors.
// Converse requires enabled tool definitions even for tool calls and results
// in history. It has no native tool choice "none"; disabling or omitting tools
// with that history returns [errors.ErrUnsupported] before provider I/O.
//
// Stop reasons. Converse reports two truncations — max_tokens for the budget
// the caller set and model_context_window_exceeded for the model's own window
// filling first — and both report as a truncation. Guardrail and content
// filtering report as a policy outcome; malformed model output and malformed
// tool use have no portable match and keep their native value in the output
// metadata.
//
// Stream termination. A messageStop event is the only claim that the message is
// whole. An event stream can end cleanly mid-message without the SDK reporting
// an error, so a stream that stops without one fails with
// [corechat.ErrInvalidResponse] rather than passing off a partial answer.
//
// Token usage. With prompt caching, Converse reports inputTokens as the
// non-cached part only and the cache counts beside it, so the store adds the
// three into the total Core reports and keeps the cache counts as breakdowns of
// it. Copying inputTokens through would understate the input by the whole
// cached prefix and put a breakdown above its own total.
//
// Request ownership. AdditionalModelRequestFields accepts provider-only
// controls. Native aliases for Core facts are rejected even when the Core
// option is absent or unsupported by this binding. This includes top_k,
// reasoning_effort, output_config.effort, and reasoningConfig.maxReasoningEffort;
// an extension cannot bypass Core admission. Static defaults and resolved
// requests use the same ownership check. Model-only token budgets and thinking
// modes remain native fields.
//
// Reasoning. Converse has no portable reasoning control, so ReasoningEffort is
// refused rather than translated into an invented token budget or a guessed
// model generation. A model's distinct native controls, such as thinking or
// reasoning_config token budgets, use AdditionalModelRequestFields.
// Signed and redacted response blocks retain their boundaries when replayed.
// Unsigned reasoning remains visible in Core output, but is excluded from later
// Converse requests, as in the documented DeepSeek multi-turn workflow.
//
// Stream shape. ConverseStream sends its metadata event — the one carrying
// usage — after messageStop, so the finish reason is held and stamped onto
// whichever delta turns out to be last. Reporting the end at messageStop put
// the usage delta after a finished stream, and a [corechat.ResponseAccumulator]
// rejects that: a consumer that already saw the answer end cannot fold
// anything more into it. Exactly one delta reports the end, and it is the one
// a consumer sees last.
//
// See https://docs.aws.amazon.com/bedrock/ for the full reference.
package bedrock
