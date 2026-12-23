// Package xiaomi calls the MiMo models of Xiaomi, through their
// OpenAI-compatible API with [NewChatCompletions] or their Anthropic-compatible
// API with [NewMessages].
//
// MiMo thinks unless [ChatRequestOptions] turns it off. It ignores temperature
// and top_p while it thinks, and always a tool choice other than auto, so these
// are errors. Options.MaxOutputTokens limits reasoning and visible output
// together.
package xiaomi
