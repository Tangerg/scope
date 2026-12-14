// Package openrouter binds OpenRouter chat through [NewChatCompletions] on its
// OpenAI-compatible endpoint and [NewMessages] on its Anthropic-compatible
// endpoint.
//
// chat.Options.ReasoningEffort and TopK own reasoning effort and top-k sampling;
// the raw request extension cannot set reasoning.effort, reasoning.enabled, or
// top_k. Native reasoning.max_tokens applies only when Core effort is absent.
// Each native reasoning detail becomes its own Core Part, with text in Part.Text
// and replay fields in ReasoningState, including an explicit empty
// reasoning_details array.
package openrouter
