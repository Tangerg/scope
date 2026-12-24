package nomic

const (
	Provider = "nomic"

	EmbeddingRequestExtensionKey = Provider + "/embedding_request"

	DefaultBaseURL = "https://api-atlas.nomic.ai/v1"
)

// See https://docs.nomic.ai/reference/endpoints/nomic-embed-text for all
// models.
const (
	ModelEmbedTextV2  = "nomic-embed-text-v2"
	ModelEmbedTextV15 = "nomic-embed-text-v1.5"
	ModelEmbedTextV1  = "nomic-embed-text-v1"
	ModelEmbedCode    = "nomic-embed-code"
)

// For retrieval, embed queries with TaskTypeSearchQuery and documents with
// TaskTypeSearchDocument.
const (
	TaskTypeSearchQuery    = "search_query"
	TaskTypeSearchDocument = "search_document"
	TaskTypeClassification = "classification"
	TaskTypeClustering     = "clustering"
)
