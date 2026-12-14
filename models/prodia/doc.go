// Package prodia binds Prodia's synchronous POST /v2/job endpoint for
// text-to-image jobs through [NewImageModel]. [image.Options].Model is the job
// type, such as "inference.flux-fast.schnell.txt2img.v2". Core owns model,
// prompt, negative prompt, dimensions, and seed; other job config uses
// [ImageRequestExtensionKey].
package prodia
