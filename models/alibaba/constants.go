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
	ModelQwen37Max   = "qwen3.7-max"
	ModelQwen37Plus  = "qwen3.7-plus"
	ModelQwen36Plus  = "qwen3.6-plus"
	ModelQwen36Flash = "qwen3.6-flash"
)

const (
	ModelEmbeddingV4 = "text-embedding-v4"
)
