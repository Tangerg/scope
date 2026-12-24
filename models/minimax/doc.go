// Package minimax calls the chat models of MiniMax, through its
// OpenAI-compatible API with [NewChatCompletions] or its Anthropic-compatible
// API with [NewMessages].
//
// MiniMax ignores the penalties in [NewChatCompletions], and top_k and stop
// sequences in [NewMessages], so setting one is an error. [NewMessages] takes
// only an automatic tool choice.
package minimax
