// Package opensearch supplies the OpenSearch engine for [elastic.Store]:
// knn_vector admission, space and encoding constraints, score projection, and
// query DSL over a borrowed OpenSearch SDK client. [NewStore] reads the mapping
// and settings and returns the shared store.
//
// The index declares content, a FLOAT32 knn_vector embedding with explicit
// dimensions and method engine, and metadata_json as [elastic.Store] requires,
// with native KNN enabled and index.derived_source.enabled false;
// index.knn.derived_source.enabled is free, because no read returns the vector.
// Default ingest or search pipelines and trained model_id fields are
// incompatible. Lucene and Faiss support l2,
// cosinesimil, and innerproduct; existing NMSLib mappings also support l1 and
// linf but cannot filter KNN, so filtered NMSLib queries return
// errors.ErrUnsupported. An omitted space follows OpenSearch's l2 default.
//
// Coordinates are checked against the native contract and never clipped: cosine
// rejects zero vectors, and Faiss SQ FP16 and automatic 2x encoding require
// indexed coordinates within [-65504, 65504] unless native clipping is enabled.
package opensearch
