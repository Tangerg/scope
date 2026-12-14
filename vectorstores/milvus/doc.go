// Package milvus stores and ranks precomputed vectors in a Milvus collection
// whose schema description is SpaceID.StorageKey(); NewStore verifies the field
// policy and the active index metric.
//
// Query ranks natively and supports no metadata filter. QueryByScan re-checks the
// membership of every returned record, but its pages and the native ranking do
// not form a snapshot. A lost or inconsistent mutation receipt is never taken
// as success.
package milvus
