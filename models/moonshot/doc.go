// Package moonshot binds Moonshot AI's Kimi models through [NewChatCompletions]
// on its OpenAI-compatible endpoint and [NewMessages] on its Anthropic-compatible
// endpoint.
//
// On the OpenAI-compatible endpoint MaxOutputTokens is sent as
// max_completion_tokens and temperature is bounded at 1. Core
// Options.ReasoningEffort is the only reasoning control. Model-specific limits,
// such as kimi-k2.6 fixing temperature in thinking mode or rejecting tool_choice
// "required", are left to the service rather than kept in a model table here.
package moonshot
