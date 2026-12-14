// Package zhipu binds Zhipu AI GLM chat and embedding through
// [NewChatCompletions] on its OpenAI-compatible endpoint and [NewMessages] on its
// Anthropic-compatible endpoint. GLM documents temperature in (0, 1) and does not
// treat 0 as greedy decoding; values outside that range are passed through for
// the service to judge.
package zhipu
