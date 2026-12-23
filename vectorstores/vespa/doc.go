// Package vespa implements a vector store over the Document API and the Search
// API of Vespa.
//
// The application package needs Vespa 8.741.10 or later and a schema of this
// form, with the width and the names of the [StoreConfig]:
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
//	      indexing: attribute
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
// The field scope_documentid is outside the document, because Vespa derives it
// and rejects a write to it. The default summary must return the document ID,
// the content, and scope_metadata. The API cannot read the schema, so NewStore
// sends no request and a mismatch fails at the first operation.
//
// QueryByScan reads the ID and the metadata of every document, without a
// snapshot, and then ranks the matches exactly. It fails if a match is not
// visible to the search yet. DeleteMatching keeps a document whose metadata
// changed after it was read. A scan counts the bytes of every response.
package vespa
