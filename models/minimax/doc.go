// Package minimax calls the chat models of MiniMax, through its
// OpenAI-compatible API with [NewChatCompletions] or its Anthropic-compatible
// API with [NewMessages].
//
// [ModelM3] accepts only the reasoning effort none, which turns its thinking
// off. [NewChatCompletions] accepts no temperature, top_p, or penalties, and
// [NewMessages] no stop sequences and only an automatic tool choice.
package minimax
