// Package vespa stores precomputed vectors through the Vespa Document API and
// ranks them by an explicitly bounded scan through the Search API. The native
// document namespace derives from the Host's logical namespace, SpaceID, and
// coordinate width.
//
// The application package requires Vespa 8.741.10 or newer and owns the metric,
// tensor width, rank profile, and query limits. Adapt the width and configured
// names in this shape:
//
//	schema scope {
//	  document scope {
//	    field content type string {
//	      indexing: summary
//	    }
//	    field scope_metadata type string {
//	      indexing: summary
//	    }
//	    field embedding type tensor<float>(x[2]) {
//	      indexing: attribute | summary
//	      attribute { distance-metric: euclidean }
//	    }
//	  }
//	  field scope_documentid type string {
//	    indexing: documentid | attribute
//	    match { exact cased }
//	    attribute: fast-search
//	  }
//	  rank-profile scope_rank {
//	    inputs { query(q) tensor<float>(x[2]) }
//	    first-phase { expression: closeness(field, embedding) }
//	  }
//	}
//
// scope_documentid sits outside the document block because Vespa derives it from
// the native document ID and refuses writes to it. The default summary must
// return the document ID, content, scope_metadata, and tensor, and
// [StoreConfig.RankingProfile] must rank solely by closeness with finite
// relevance in [0,1]. Vespa exposes no schema API here, so NewStore performs no
// I/O, and because a rank profile does not prove an ANN index, Store does not
// implement Querier.
//
// QueryByScan visits the whole source, checks every tensor's width, filters by
// Core semantics, and then ranks the selection with exact nearestNeighbor
// queries, failing on degraded coverage or a missing document. The grant counts
// visited records and native JSON bytes, including continuation pages and
// ranking responses. DeleteMatching removes each selected document with a
// test-and-set condition on its observed scope_metadata, which protects metadata
// but not text- or vector-only changes. Upsert replaces documents by native put.
// A failed write or delete can leave an earlier prefix applied.
package vespa
