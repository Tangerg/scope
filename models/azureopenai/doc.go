// Package azureopenai binds Azure OpenAI's v1 API, which needs no dated
// api-version. BaseURL is the complete v1 base URL, such as
// "https://RESOURCE.openai.azure.com/openai/v1/", model names are deployment
// names, and authentication uses the API key. MaxOutputTokens is sent as
// max_completion_tokens, the only limit Azure's reasoning models accept.
package azureopenai
