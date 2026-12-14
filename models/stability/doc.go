// Package stability binds Stability AI's v2beta /stable-image/generate endpoints
// through [NewImageModel]. Aspect ratio, negative prompt, seed, style preset, and
// output format use [image.Options] and its extensions; cfg_scale applies only to
// SD 3.5, and unknown style presets are rejected before transport.
//
// A generation the safety classifier stops still answers 200 with substitute
// image bytes, so the adapter reads finish_reason from the JSON envelope and
// returns CONTENT_FILTERED, or any unclassifiable reason, as an error.
package stability
