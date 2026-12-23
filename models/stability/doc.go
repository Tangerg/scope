// Package stability generates images with the v2beta API of Stability AI.
// Stability retired the API on December 10, 2026.
//
// Stability takes an aspect ratio instead of a size, so Options.Width and
// Options.Height are errors, and aspect_ratio goes under [RequestExtensionKey].
// cfg_scale works only with an SD 3.5 model. A generation that Stability
// filters is an error.
package stability
