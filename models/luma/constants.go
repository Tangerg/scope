package luma

import "time"

const (
	Provider = "luma"
)

const (
	ImageRequestExtensionKey = Provider + "/image_request"
	ResponseExtensionKey     = Provider + "/response"
	DefaultBaseURL           = "https://agents.lumalabs.ai/v1"
	DefaultPollInterval      = 2 * time.Second
	DefaultPollTimeout       = 5 * time.Minute
	ModelUni1                = "uni-1"
	ModelUni1Max             = "uni-1-max"
)
