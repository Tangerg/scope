// Package ollama calls the chat and embedding APIs of Ollama, and its
// OpenAI-compatible chat API with [NewChatCompletions].
//
// [Chat] takes think from [RequestExtensionKey], and Options.ReasoningEffort is
// an error. Through both APIs, Ollama replaces a level that the model does not
// have by its default. keep_alive is a number of seconds or a Go duration, and
// a negative value keeps the model loaded. A stream that ends before Ollama
// reports done fails with [corechat.ErrInvalidResponse].
//
// Ollama cuts a text that is too long to embed without saying so. Set truncate
// to false in the request extension to get an error instead.
package ollama
