// Package minimax calls the chat models of MiniMax, through its
// OpenAI-compatible API with [NewChatCompletions] or its Anthropic-compatible
// API with [NewMessages].
//
// Only [ModelM31Flash] accepts a reasoning effort, and it always thinks.
// [NewChatCompletions] accepts no temperature, top_p, or penalties, and
// [NewMessages] no stop sequences and only an automatic tool choice.
package minimax
