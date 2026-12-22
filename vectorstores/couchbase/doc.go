// Package couchbase stores precomputed vectors in an exclusively bound Couchbase
// collection whose name StoreConfig.CollectionName derives from the encoder space
// and width. The Host provisions it; InitializeSchema creates only its primary
// index, and construction checks SQL++ VECTOR_DISTANCE.
//
// Coordinates must lie in the float32 range, and cosine needs a positive squared
// norm, because VECTOR_DISTANCE otherwise returns NULL. Each JSON value must fit
// 20 MiB and each ID 246 bytes. A primary index is not a vector index, so
// QueryByScan and DeleteMatching read every document of the collection, charging
// each native result row before decoding it. A query row carries the distance the
// server measured, and no row carries a vector. Request-plus reads give no
// collection-wide snapshot, and conditional deletion verifies each captured CAS.
package couchbase
