// Package qdrant stores and ranks precomputed coordinates in one Qdrant
// collection with a single unnamed dense float32 vector and its encoder space ID
// in collection metadata under SpaceMetadataKey.
//
// A point holds its text, the exact metadata_json, and a derived metadata_terms
// keyword array; index metadata_terms as a keyword payload when native policy
// requires it. Top-level string equality and inequality, null tests, and their
// Boolean combinations compile to native conditions applied before TopK; other
// predicates are unsupported. Writes wait for native application, and a lost
// acknowledgment leaves its IDs unconfirmed.
package qdrant
