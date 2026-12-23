// Package groq calls the OpenAI-compatible chat API of Groq.
//
// Each model accepts only some of the reasoning efforts.
// Options.MaxOutputTokens limits reasoning and visible output together. A JSON
// Schema as the output format is an error, because Groq does not stream it.
package groq
