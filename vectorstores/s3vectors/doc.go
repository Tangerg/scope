// Package s3vectors stores precomputed vectors in an Amazon S3 vector index
// provisioned with NonFilterableKeys(space), which NewStore verifies with the
// key, dimensions, and metric.
//
// Query ranks natively and supports no metadata filter. Scan pages through the
// whole index; it is complete on success but not a snapshot. Writes check
// float32 narrowing and native request limits for the whole batch before the
// first put.
package s3vectors
