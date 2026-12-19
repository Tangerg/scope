// Package jsonschema derives, parses, and validates JSON Schema contracts.
//
// It is a foundation module below Core: it owns no AI vocabulary, so a host
// framework can describe and admit JSON values without inheriting model
// protocols. Core builds tool signatures and structured output on it, and
// every other consumer uses the same Schema rather than a second compiler.
//
// [For] derives a Draft 2020-12 schema from a Go type's encoding/json/v2
// wire, honoring [Modeler], [Enumerator], [Patterned], and [Constrained] where
// a type's wire differs from its Go shape. [Parse] admits an external schema
// document. A [Schema] validates raw JSON with exact numbers, so admission never
// rounds a value that the encoder would emit unchanged. The
// [github.com/Tangerg/scope/jsonschema/jsoncodec] package preserves that same
// representation for custom protocol codecs on shared JSON streams.
package jsonschema
