// Package fireworks calls the OpenAI-compatible chat API of Fireworks AI.
//
// Fireworks lowers max_tokens to what fits the context window, so the output
// can end below Options.MaxOutputTokens with the finish reason length. Set
// context_length_exceeded_behavior to "error" under [OpenAIRequestExtensionKey]
// to get an error instead.
package fireworks
