// Package ollama calls the chat and embedding APIs of Ollama, and its
// OpenAI-compatible chat API with [NewChatCompletions].
//
// [Chat] sends Options.ReasoningEffort as the level of think. A model without
// levels takes a boolean think from [RequestExtensionKey]. Through both APIs,
// Ollama replaces a level that the model does not have by its default.
// keep_alive is a number of seconds or a Go duration, and a negative value
// keeps the model loaded. A stream that ends before Ollama reports done fails
// with [corechat.ErrInvalidResponse].
//
// Ollama cuts a text that is too long to embed without saying so. Set truncate
// to false in the request extension to get an error instead.
package ollama
