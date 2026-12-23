// Package opensearch opens an [elastic.Store] over an OpenSearch index.
//
// The embedding is a knn_vector of floats with an explicit dimension, a method
// that names its engine, and no model_id. The index sets index.knn to true and
// index.derived_source.enabled to false, and has no default search pipeline.
//
// Lucene and Faiss take the spaces l2, cosinesimil, and innerproduct. NMSLIB
// also takes l1 and linf, but QueryByScan fails with [errors.ErrUnsupported] on
// it. A mapping without a space means l2. Cosine rejects a zero vector. Faiss
// rejects a coordinate outside [-65504, 65504] when it encodes FP16 without
// clipping, which it also does for the compression level 2x.
package opensearch
