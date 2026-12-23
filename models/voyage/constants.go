package voyage

const (
	Provider = "voyage"
)

const (
	EmbeddingRequestExtensionKey = Provider + "/embedding_request"
	RerankRequestExtensionKey    = Provider + "/rerank_request"

	DefaultBaseURL = "https://api.voyageai.com/v1"

	Model4Large = "voyage-4-large"
	Model4      = "voyage-4"
	Model4Lite  = "voyage-4-lite"

	ModelRerank25     = "rerank-2.5"
	ModelRerank25Lite = "rerank-2.5-lite"
)
