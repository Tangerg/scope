// Package openrouter calls the chat models behind OpenRouter, through its
// OpenAI-compatible API with [NewChatCompletions] or its Anthropic-compatible
// API with [NewMessages]. reasoning.max_tokens in a request extension and
// Options.ReasoningEffort exclude each other.
package openrouter
