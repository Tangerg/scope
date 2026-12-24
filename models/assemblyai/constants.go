package assemblyai

import (
	"time"
)

const (
	Provider = "assemblyai"
)

const (
	RequestExtensionKey  = Provider + "/request"
	ResponseExtensionKey = Provider + "/response"

	DefaultBaseURL      = "https://api.assemblyai.com/v2"
	DefaultPollInterval = 2 * time.Second
	DefaultPollTimeout  = 30 * time.Minute
)

const (
	ModelSTT37      = "assemblyai-stt-3-7"
	ModelUniversal2 = "universal-2"
)
