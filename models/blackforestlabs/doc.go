// Package blackforestlabs binds Black Forest Labs' FLUX image generation through
// [NewImageModel], which submits to /v1/{model}, follows the returned polling_url,
// and downloads the short-lived signed output.
//
// Downloads accept the official BFL HTTPS namespace, its Azure delivery origin,
// and ImageModelConfig.OutputOrigins, and never carry credentials or cookies.
// Output encoding uses image.Options.OutputFormat; steps, guidance, raw,
// safety_tolerance, prompt_upsampling, and image_prompt use
// ImageRequestExtensionKey.
package blackforestlabs
