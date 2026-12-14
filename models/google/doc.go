// Package google binds Gemini through the Gemini Developer API: native chat,
// embedding, image, speech, transcription, and token counting, plus
// [NewChatCompletions] for Gemini's OpenAI-compatible chat endpoint. Package
// vertexai binds the same native protocol through Vertex AI.
//
// Constructors take a context because building a Gen AI client may resolve
// credentials over the network. [NewChatCompletions] and [NewImageModel] borrow
// the host's HTTP policy instead.
//
// # Chat
//
// Core owns sampling, output format, reasoning effort, system messages, function
// tools, and tool choice; native config that sets them again is rejected even
// when the Core value is absent. Safety, grounding, modalities, and thinking
// budget remain available as request extensions in the SDK's camelCase fields,
// and a thinking budget excludes Core reasoning effort. Each call produces one
// candidate. Code execution is rejected because Core cannot replay its output.
// Thought signatures and Google-managed server tool parts replay in their
// original positions.
//
// # Other modalities
//
// [NewImageModel] uses the Gemini Interactions API, configured by
// [ImageGenerationOptions] under [ImageRequestExtensionKey]; only a completed
// interaction produces an image. [NewSpeechModel] is unary Gemini 2.5 speech and
// [NewStreamingSpeechModel] is Gemini 3.1 speech, whose Call aggregates Stream
// and discards partial audio on error; SpeechModelConfig.MaxResponseBytes bounds
// Call's audio. Embedding extensions admit taskType, title, mimeType,
// autoTruncate (Vertex AI only), documentOcr, and audioTrackExtraction.
//
// # Failures
//
// A request rejected before it is sent reports NotExecuted; a failure after it
// was sent is Unknown. Truncated, blocked, or unterminated output returns the
// modality's ErrInvalidResponse rather than partial success, and an invalid
// citation fails the call rather than disappearing from it.
package google
