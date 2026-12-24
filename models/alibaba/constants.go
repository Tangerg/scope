package alibaba

const (
	Provider = "alibaba"
)

const (
	BaseURLChina = "https://dashscope.aliyuncs.com/compatible-mode/v1"

	// BaseURLIntl serves accounts outside mainland China, from Singapore.
	BaseURLIntl = "https://dashscope-intl.aliyuncs.com/compatible-mode/v1"
)

// See https://help.aliyun.com/zh/model-studio/getting-started/models for all
// models.
const (
	ModelQwen4Max    = "qwen4-max"
	ModelQwen37Plus  = "qwen3.7-plus"
	ModelQwen38Flash = "qwen3.8-flash"
)

const (
	ModelQwen37TextEmbedding      = "qwen3.7-text-embedding"
	ModelQwen37TextEmbeddingFlash = "qwen3.7-text-embedding-flash"
	ModelEmbeddingV4              = "text-embedding-v4"
)
