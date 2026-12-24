package voyage

const (
	Provider = "voyage"
)

const (
	EmbeddingRequestExtensionKey = Provider + "/embedding_request"
	RerankRequestExtensionKey    = Provider + "/rerank_request"

	DefaultBaseURL = "https://api.voyageai.com/v1"
)

// See https://docs.voyageai.com/docs/embeddings and
// https://docs.voyageai.com/docs/reranker for all models.
const (
	Model4Large = "voyage-4-large"
	Model4      = "voyage-4"
	Model4Lite  = "voyage-4-lite"
	ModelCode4  = "voyage-code-4"

	ModelRerank3     = "rerank-3"
	ModelRerank3Lite = "rerank-3-lite"
)
