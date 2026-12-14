// Package perplexity binds Perplexity's Agent API through the OpenAI Responses
// protocol at https://api.perplexity.ai/v1/responses.
//
// chat.Options.Model selects one model; effort-only selection and the native
// model fallback chain are outside this binding. RequestOptions selects agent
// effort, step budget, retrieval storage, and built-in tools, while reasoning
// effort, output format, and custom function tools stay with Core. The complete
// native output, including search results and costs, is kept under
// ResponseExtensionKey.
package perplexity
