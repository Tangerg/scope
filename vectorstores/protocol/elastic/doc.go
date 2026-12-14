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
// record's native _id, at most 512 UTF-8 bytes, is its only identity. Media is
// unsupported.
//
// Every mutation is admitted completely before the first NDJSON group is sent;
// MaxBulkBytes bounds each group, including action framing. Query sends only
// native nearest-neighbor searches and supports no metadata filter. QueryByScan
// selects candidates through a budgeted Scroll and ranks them by native score
// before Core normalization, so saturated scores keep their order; selection and
// ranking are separate reads. DeleteMatching deletes each record only at the
// sequence number and primary term it was selected at, so a concurrent change is
// a conflict rather than a blind deletion. DeleteIDs deletes unconditionally.
// A scroll's point-in-time snapshot does not repeat documents, and every cursor
// it opened is released, even after an error.
package elastic
