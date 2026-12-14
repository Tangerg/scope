// Package xai binds xAI's Grok models through the OpenAI-compatible Chat
// Completions API, with image input, structured output, reasoning effort, and
// custom function calling. xAI's server-side search, code execution, and
// collections tools belong to its Responses API and are not exposed.
//
// MaxOutputTokens is sent as max_completion_tokens, which xAI applies to visible
// output only, not to reasoning or function-call tokens.
package xai
