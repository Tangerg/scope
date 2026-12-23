// Package moonshot calls the Kimi models of Moonshot AI, through their
// OpenAI-compatible API with [NewChatCompletions] or their Anthropic-compatible
// API with [NewMessages]. Moonshot itself checks the limits of a single model,
// such as the fixed temperature of a thinking kimi-k2.6.
package moonshot
