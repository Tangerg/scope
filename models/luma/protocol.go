package luma

import "time"

const (
	headerContentType = "Content-Type"
	outputFormatJPG   = "jpg"
	metadataOutput    = "luma/output"
	// An origin-bound client replaces the SDK's own, so the binding restores its
	// header deadline.
	defaultResponseHeaderTimeout = 10 * time.Minute
)
