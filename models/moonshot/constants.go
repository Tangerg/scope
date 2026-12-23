package moonshot

const (
	Provider = "moonshot"
)

// The endpoints of [NewChatCompletions], in mainland China and elsewhere.
const (
	BaseURL = "https://api.moonshot.cn/v1"

	BaseURLIntl = "https://api.moonshot.ai/v1"
)

// The endpoints of [NewMessages], in mainland China and elsewhere. It appends
// v1/messages.
const (
	BaseURLAnthropic = "https://api.moonshot.cn/anthropic"

	BaseURLIntlAnthropic = "https://api.moonshot.ai/anthropic"
)

// See https://platform.kimi.com/docs/models for all models.
const (
	ModelK3              = "kimi-k3"
	ModelK31Pro          = "kimi-k3.1-pro"
	ModelK31ProHighSpeed = "kimi-k3.1-pro-highspeed"
)
