package cohere

const (
	Provider = "cohere"
)

const (
	EmbeddingRequestExtensionKey = Provider + "/embedding_request"
	RerankRequestExtensionKey    = Provider + "/rerank_request"

	RerankRequestIDMetadataKey   = "cohere/request_id"
	RerankSearchUnitsMetadataKey = "cohere/search_units"
	BilledInputTokensMetadataKey = "cohere/billed_input_tokens"
)

const ModelRerankV35 = "rerank-v3.5"
