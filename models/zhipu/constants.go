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
	ModelGLM54       = "glm-5.4"
	ModelGLM53       = "glm-5.3"
	ModelGLM53Flash  = "glm-5.3-flash"
	ModelGLM53FlashX = "glm-5.3-flashx"
)

const (
	ModelEmbedding3 = "embedding-3"
)
