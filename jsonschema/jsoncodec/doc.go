// Package jsoncodec gives a protocol ownership of its JSON representation
// inside an encoding/json/v2 stream. A codec borrows the current encoder
// or decoder and uses a distinct wire type to avoid calling itself.
//
// The enclosing codec still controls layout and escaping. Inside the value,
// caller callbacks cannot access private storage, change numeric values,
// drop required zeroes or relax admission. An explicit callback for the
// protocol type itself replaces its codec and assumes its responsibilities.
// Use [Unmarshal] for a complete document. [Decode] and [Admit] consume one
// value at a time from an existing decoder. Admit is for concrete values.
// Use Decode with a pointer when the wire explicitly allows null.
package jsoncodec
