package minimax

const (
	Provider = "minimax"
)

// The endpoints of [NewChatCompletions].
const (
	BaseURLIntl = "https://api.minimax.io/v1"

	BaseURLChina = "https://api.minimaxi.com/v1"
)

// The endpoints of [NewMessages], which appends v1/messages.
const (
	BaseURLIntlAnthropic = "https://api.minimax.io/anthropic"

	BaseURLChinaAnthropic = "https://api.minimaxi.com/anthropic"
)

// See https://platform.minimaxi.com/docs/guides/models-intro for all models.
const (
	ModelM4          = "MiniMax-M4"
	ModelM4HighSpeed = "MiniMax-M4-Highspeed"
	ModelM31Flash    = "MiniMax-M3.1-Flash"
	ModelM3          = "MiniMax-M3"
)
