// Package zhipu calls the GLM models of Zhipu AI: chat through their
// OpenAI-compatible API with [NewChatCompletions] or their Anthropic-compatible
// API with [NewMessages], and embedding with [NewEmbeddingModel]. GLM takes a
// temperature above 0 and below 1, and checks it itself.
package zhipu
