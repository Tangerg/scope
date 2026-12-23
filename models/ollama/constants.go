package ollama

const (
	Provider = "ollama"
)

const (
	// EmbeddingRequestExtensionKey holds the fields of /api/embed that Core
	// does not have.
	EmbeddingRequestExtensionKey = Provider + "/embedding_request"

	DefaultBaseURL = "http://127.0.0.1:11434"

	// OpenAICompatPath is the path of the OpenAI-compatible API, which
	// [NewChatCompletions] appends to BaseURL.
	OpenAICompatPath = "/v1"
)
