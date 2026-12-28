package perplexity

import openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"

const (
	Provider            = "perplexity"
	BaseURL             = "https://api.perplexity.ai/v1"
	RequestExtensionKey = Provider + "/request"
	// ResponseExtensionKey holds the whole response as received, with its
	// search results, citations, tool output, and cost.
	ResponseExtensionKey = Provider + openaiprotocol.ResponsesResponseExtensionSuffix
	// StreamEventExtensionKey holds the events of a stream as received.
	StreamEventExtensionKey = Provider + openaiprotocol.ResponsesStreamEventExtensionSuffix
)
