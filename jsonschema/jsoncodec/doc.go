// Package jsoncodec implements the JSON codec of a type by encoding and decoding
// a separate wire type, which must not have the JSON methods of the first.
// Options and callbacks of the enclosing encoder or decoder change only the
// spacing and escaping of a value, not its content.
//
// Decoding refuses unknown and duplicate members, turns the numbers held by an
// any into [json.Number], and returns the zero value on failure.
package jsoncodec
