// Package xiaomi binds Xiaomi MiMo chat through [NewChatCompletions] on its
// OpenAI-compatible endpoint and [NewMessages] on its Anthropic-compatible
// endpoint, which authenticates with api-key.
//
// MiMo documents settings it silently discards, and both adapters refuse them
// instead: a tool_choice other than auto, and temperature or top_p while
// thinking, which is the default mode. Disabling thinking through
// [ChatRequestOptions] under [RequestExtensionKey], the only thinking control
// for either protocol, restores sampling. Temperature is bounded at 1.5 and TopP
// must be at least 0.01. On the OpenAI-compatible endpoint MaxOutputTokens is
// sent as max_completion_tokens, which bounds visible and reasoning tokens
// together.
package xiaomi
