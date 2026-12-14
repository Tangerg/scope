// Package groq binds Groq's OpenAI-compatible chat API.
//
// service_tier and reasoning_format reach the wire through the namespaced
// request extension. Core reasoning effort accepts Groq's vocabulary (none,
// default, low, medium, high, xhigh), of which each model accepts its own
// subset. MaxOutputTokens is sent as max_completion_tokens, which also bounds
// reasoning tokens. JSON Schema output is unsupported because Groq excludes
// streaming from that mode and Call shares the streaming exchange; JSON object
// output remains available.
package groq
