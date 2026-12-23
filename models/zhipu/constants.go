package zhipu

const (
	Provider = "zhipu"
)

const (
	// BaseURL is the endpoint of [NewChatCompletions] and [NewEmbeddingModel].
	BaseURL = "https://open.bigmodel.cn/api/paas/v4"

	// BaseURLAnthropic is the endpoint of [NewMessages], which appends
	// v1/messages.
	BaseURLAnthropic = "https://open.bigmodel.cn/api/anthropic"
)

// See https://docs.bigmodel.cn/cn/guide/start/model-overview for all models.
const (
	ModelGLM52       = "glm-5.2"
	ModelGLM47       = "glm-4.7"
	ModelGLM47FlashX = "glm-4.7-flashx"
)

const (
	ModelEmbedding3 = "embedding-3"
)
