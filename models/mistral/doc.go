// Package mistral binds Mistral AI: chat with structured content and thinking
// chunks through [NewChat], embeddings with output_dimension through
// [NewEmbeddingModel], and Mistral's native moderation shape through
// [NewModerationModel]. The agents and fill-in-the-middle endpoints are not
// exposed.
//
// Core Options.ReasoningEffort is the only reasoning control; native request
// extensions reject it and unknown fields. Each native thinking chunk becomes its
// own Core reasoning Part, and replay rebuilds native thinking from those parts.
//
// A chunk carrying finish_reason is the only proof that a stream completed; a
// stream that ends without one fails with [corechat.ErrInvalidResponse]. Both
// length and model_length report as truncation, error and unrecognized reasons
// map to [corechat.FinishReasonOther], and every response keeps the native reason
// as NativeFinishReason.
package mistral
