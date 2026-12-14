// Package minimax binds MiniMax chat through [NewChatCompletions] on its
// OpenAI-compatible endpoint and [NewMessages] on its Anthropic-compatible
// endpoint.
//
// Core Options.ReasoningEffort is admitted only for MiniMax-M3.1-Flash (low,
// medium, high, xhigh, max), which cannot disable thinking. Reasoning text stays
// in Part.Text and native replay fields in ReasoningState, including an explicit
// empty reasoning_details array; reasoning issued by another provider is never
// replayed as MiniMax reasoning. Messages admits only automatic tool choice.
package minimax
