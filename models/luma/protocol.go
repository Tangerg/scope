package luma

import "time"

const (
	headerContentType = "Content-Type"
	outputFormatJPG   = "jpg"
	// The SDK sets this timeout only in its own default HTTP client.
	defaultResponseHeaderTimeout = 10 * time.Minute
)
