// Package deepseek binds DeepSeek's OpenAI-compatible chat API through
// [NewChatCompletions]. reasoning_content decodes into a
// [corechat.PartReasoning] and is replayed on every prior assistant turn, as
// DeepSeek requires when a request includes tools.
//
// Core Options.ReasoningEffort owns both thinking mode and intensity: "none"
// disables thinking, and "low", "high", and "max" enable it; DeepSeek defaults to
// high. Thinking mode rejects temperature and required or named tool choices.
// Flash honors top_p only while thinking, within [0.95, 1], V4 Pro only while not
// thinking, and top_p for an unknown model is rejected. Other controls use the
// typed [RequestOptions] extension. The beta prefix-completion protocol is not
// supported.
package deepseek
