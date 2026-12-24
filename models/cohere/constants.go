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

// See https://docs.cohere.com/docs/models for all models.
const (
	ModelEmbedV5Pro   = "embed-v5.0-pro"
	ModelEmbedV5Fast  = "embed-v5.0-fast"
	ModelRerankV5Pro  = "rerank-v5.0-pro"
	ModelRerankV5Fast = "rerank-v5.0-fast"
)
