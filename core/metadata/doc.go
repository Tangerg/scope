// Package metadata stores JSON values for Core protocol types.
//
// Use [Map.Set] or [FromValues] at write boundaries. [Map.Decode] uses the
// target Go type and its numeric limits. [Map.Value] and [Map.Values] retain
// numbers as json.Number throughout the decoded tree. [Map.Raw] returns
// detached JSON for consumers that need the encoded representation.
//
// [Extensions] carries namespaced provider settings. [Extensions.Decode] is the
// one place that admits them, so a provider declares its settings as a type and
// needs no second list of what to refuse.
//
// The zero [Map] encodes as null and is omitted by omitzero. [NewMap]
// represents an explicit empty object. Both accept writes.
package metadata
