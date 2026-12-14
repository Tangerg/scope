// Package ollama binds Ollama's native chat and embedding APIs, plus
// [NewChatCompletions] for its OpenAI-compatible chat endpoint.
//
// Native chat configures think only through RequestExtensionKey, accepting a
// boolean or a thinking level, and rejects Core ReasoningEffort. keep_alive
// accepts numeric seconds or a Go duration string; negative values keep the
// model loaded indefinitely. A chunk with done true is the only proof that a
// generation finished, so a stream that ends before it fails with
// [corechat.ErrInvalidResponse].
//
// Ollama's embed endpoint truncates input past the context window by default
// without reporting it; set truncate to false through the request extension to
// get an error instead.
package ollama
