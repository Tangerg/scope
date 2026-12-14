// Package bedrock binds AWS Bedrock Runtime, a gateway to foundation models from
// Anthropic, Meta, Mistral, Amazon, Cohere, AI21, Stability, and others.
//
// [NewChat] uses the provider-agnostic ConverseStream API; Call aggregates Stream
// through Core's ResponseAccumulator. [NewEmbeddingModel] uses the native
// InvokeModel contracts of Titan Text Embeddings V1 and V2 and Cohere Embed V3
// and V4, configured by [EmbeddingRequestOptions] under
// [EmbeddingRequestExtensionKey]. Models are selected by Bedrock model ID or by a
// regional or cross-region inference profile ID, such as
// "us.anthropic.claude-sonnet-4-20250514-v1:0".
//
// Without explicit Credentials, authentication follows the SDK's ambient
// credential and bearer configuration; explicit Credentials bind SigV4 to that
// identity. The SDK resolves regional endpoints, and redirects are refused
// because they can change the signed destination.
//
// AdditionalModelRequestFields carries provider-only controls such as thinking
// budgets, but never a native alias of a Core option: top_k and the reasoning
// effort fields are rejected even when the Core value is absent. Converse has no
// portable reasoning control, so Core ReasoningEffort is refused. Converse also
// has no tool choice "none", so history containing tool calls with tools
// disabled returns [errors.ErrUnsupported] before provider I/O.
//
// Both max_tokens and model_context_window_exceeded report as truncation;
// guardrail and content filtering report as a policy outcome. A stream that ends
// without messageStop fails with [corechat.ErrInvalidResponse]. Reported input
// tokens include prompt-cache reads and writes, which remain as breakdowns.
package bedrock
