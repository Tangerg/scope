// Package elasticsearch opens an [elastic.Store] over an Elasticsearch index.
//
// The embedding is an indexed dense_vector of floats with explicit dims, and
// its similarity is cosine, l2_norm, dot_product, or max_inner_product. The
// source mode must be stored. A vector needs a finite magnitude, a nonzero one
// for cosine, and a magnitude of one for dot_product. A search uses the default
// num_candidates of Elasticsearch.
package elasticsearch
