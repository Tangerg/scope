// Package elastic owns the vector-store protocol shared by Elasticsearch and
// OpenSearch: Store, its record layout, bulk writes, scrolls, and ranking. An
// Engine supplies what differs between them: SDK transport, embedding-field
// admission, vector constraints, score projection, and nearest-neighbor syntax.
// The module imports neither native SDK.
//
// The index mapping declares exactly content (text), the engine's embedding
// field, and metadata_json (keyword with index:false and doc_values:false) under
// dynamic:strict with complete stored _source, and binds
// _meta.scope_vector_space to the Host's encoder space. Aliases, required
// routing, runtime or derived fields, and dynamic templates are incompatible. A
// record's native _id, at most 512 UTF-8 bytes, is its only identity.
//
// Every mutation is admitted completely before the first NDJSON group is sent;
// MaxBulkBytes bounds each group, including action framing. No read returns a
// stored vector. Query sends only native nearest-neighbor searches and supports
// no metadata filter. QueryByScan reads the metadata of every record in one
// budgeted scroll and ranks the matches by native score before Core
// normalization, so saturated scores keep their order; selection and ranking are
// separate reads. A scan charges the bytes of its pages, and its deadline covers
// the ranking or deletion that follows. DeleteMatching deletes each record only
// at the sequence number and primary term it was selected at, so a concurrent
// change is a conflict rather than a blind deletion. DeleteIDs deletes
// unconditionally. A scroll's point-in-time snapshot does not repeat documents,
// and every cursor it opened is released, even after an error.
package elastic
