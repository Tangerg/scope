// Package google calls the Gemini API of Google. [NewChatCompletions] calls its
// OpenAI-compatible endpoint. Package vertexai calls the same models through
// Vertex AI.
//
// A request asks for one candidate. A thinking budget and
// [corechat.Options].ReasoningEffort exclude each other. Thought signatures and
// the parts of server tools go back to Gemini at the positions where they came
// from.
//
// A prompt that Gemini blocks fails with [invocation.FailureFailed], and an
// answer that it blocks has the finish reason
// [corechat.FinishReasonContentFilter]. An image, a transcript, or speech that
// Gemini blocks or cuts also fails with [invocation.FailureFailed].
package google
