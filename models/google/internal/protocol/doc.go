// Package protocol implements the Google Gen AI wire protocol shared by the
// Gemini and Vertex AI packages.
//
// The SDK has no request-only API, so complete GenerateContent requests are
// prepared through the public SDK against a local capture transport; Scope then
// performs the HTTP exchange and strict response decoding itself. Admitted opaque
// JSON payloads replace their SDK slots so numbers never pass through the SDK's
// float64 representation.
package protocol
