// Package embedding defines the text-to-vector protocol and its single-method
// provider interface. Build input with NewRequest. Dimension discovery belongs to
// the consuming workflow because it requires an actual request; numeric
// coordinates and storage precision belong to core/vector.
package embedding
