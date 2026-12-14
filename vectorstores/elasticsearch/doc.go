// Package elasticsearch supplies the Elasticsearch engine for [elastic.Store]:
// dense_vector admission, similarity constraints, score projection, and query DSL
// over a borrowed Elasticsearch SDK client. [NewStore] reads the mapping and
// settings and returns the shared store.
//
// The index declares content, an indexed FLOAT32 dense_vector embedding with
// explicit dimensions, and metadata_json as [elastic.Store] requires; ingest
// pipelines and per-document routing are incompatible. Reads request vectors
// explicitly, so Elasticsearch 9.2 and later excluding them from _source by
// default does not matter. cosine, l2_norm, dot_product, and max_inner_product
// similarities are supported, with their native magnitude and unit-vector
// constraints checked before publication. Native KNN keeps its own candidate
// defaults.
package elasticsearch
