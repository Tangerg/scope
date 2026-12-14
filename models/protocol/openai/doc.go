// Package openai implements the OpenAI wire protocols for OpenAI and for
// compatible provider endpoints.
//
//   - [NewChatCompletions]: chat over Chat Completions, with tool calling,
//     streaming, vision and audio input, and audio output.
//   - [NewResponses]: chat over the Responses API, with ordered reasoning and
//     tool replay, hosted and client tool search, streaming, multimodal input,
//     and complete-request input-token counting.
//   - [NewEmbeddingModel], [NewImageModel], [NewModerationModel],
//     [NewSpeechModel], [NewTranscriptionModel], and [NewAudioTranslationModel],
//     which translates any source language to English as a transcription.Model.
//
// Model IDs are openai-go constants such as [openaisdk.ChatModelGPT5_6Sol].
// [ChatCompletions.ListModels] and [Responses.ListModels] discover the IDs
// visible to a credential within caller-supplied budgets, completely or not at
// all.
//
// # Configuration
//
// A binding's Config struct is its only configuration source; the process
// environment is never read. An empty BaseURL selects the SDK production
// endpoint, authenticated remote endpoints require HTTPS, and construction
// freezes the effective configuration. APIKey is the only credential; Headers
// cannot add another.
//
// A compatible provider reuses [NewChatCompletions] with one typed
// [DialectConfig]. Its provider namespace keys request extensions, raw response
// details, and reasoning replay, so provider-only fields such as
// reasoning_content stay out of OpenAI's native behavior and compatible
// endpoints never carry OpenAI metadata.
//
// # Requests
//
// Fields Core does not model reach the wire through request extensions scoped to
// the endpoint provider. Extensions cannot set what Core or the binding owns: n,
// top_k (projected only when the dialect enables SupportsTopK), or streaming for
// the unary image, transcription, and translation calls. Responses rejects
// frequency_penalty, presence_penalty, top_k, and stop. Chat Completions asks
// for stream usage by default; missing provider usage stays unknown rather than
// zero. Strict output schemas lower representable allOf intersections and fail
// with chat.ErrUnsupportedOutputFormat rather than weakening the caller's schema.
//
// # Responses
//
// Unary JSON bodies and error envelopes are admitted within
// httpguard.DefaultMaxJSONResponseBytes, and successful SSE applies that budget
// to each event. SpeechModelConfig.MaxResponseBytes bounds Call's aggregate
// audio. An oversized result never becomes partial success. Responses keeps each
// reasoning segment as its own Core Part and replays only complete state issued
// under the same provider namespace; a stream that ends before its terminal
// response returns chat.ErrInvalidResponse.
package openai
