// Package fireworks binds Fireworks AI's OpenAI-compatible chat API.
// context_length_exceeded_behavior, prompt_cache_max_len, and grammar
// response_format reach the wire through the namespaced request extension.
//
// By default Fireworks lowers max_tokens to fit the context window instead of
// rejecting the request, so output may stop below the caller's MaxOutputTokens
// with a length finish reason; set context_length_exceeded_behavior to "error"
// for OpenAI's behavior.
package fireworks
