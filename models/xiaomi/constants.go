package xiaomi

const (
	Provider = "xiaomi"
)

const (
	// BaseURL is the endpoint of [NewChatCompletions].
	BaseURL = "https://api.xiaomimimo.com/v1"
)

const (
	// BaseURLAnthropic is the endpoint of [NewMessages], which appends
	// v1/messages.
	BaseURLAnthropic = "https://api.xiaomimimo.com/anthropic"
)

// See https://mimo.mi.com/static/docs/quick-start/summary/model.md for all
// models.
const (
	ModelV26Pro   = "mimo-v2.6-pro"
	ModelV26Flash = "mimo-v2.6-flash"
)
