// Package luma binds Luma's uni-1 image generation through the official Go SDK.
// [NewImageModel] submits to /v1/generations, polls, and downloads the expiring
// output, which ImageModelConfig.OutputOrigins must authorize and which receives
// no credentials or cookies. Core owns prompt, model, and output format; other
// options use ImageRequestOptions under ImageRequestExtensionKey. Downloads are
// bounded by MaxOutputBytes and metadata by httpguard.DefaultMaxJSONResponseBytes.
package luma
