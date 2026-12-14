// Package image defines the image-generation protocol and its single-method
// [Model] capability. NewRequest captures the prompt; Options carries
// dimensions, negative prompt, seed, and output MIME type. Outputs are
// media.Media values, one for every image the provider returned.
package image
