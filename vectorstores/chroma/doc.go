// Package chroma adapts a Host-owned Chroma collection to vectorstore.Upserter,
// vectorstore.Querier, and vectorstore.IDDeleter. It never creates collections,
// writes schema metadata, or closes the borrowed SDK handle.
//
// The Host records the encoder space in collection metadata under
// SpaceMetadataKey and inserts a first vector, since Chroma reports width zero
// until then, before handing over a freshly resolved collection. The handle's
// metadata is not a live schema lock, so reopen after administrative changes.
// Each document keeps its ID, text, and exact metadata JSON in one
// scope_metadata string; media is unsupported.
//
// Query is native ANN only and supports no metadata filter. Scan pages through Get
// and is not consistent with concurrent writes, so quiesce writers when
// membership must be repeatable. Chroma cannot delete atomically by an arbitrary
// predicate, so Store does not implement vectorstore.FilterDeleter.
package chroma
