// Package typesense implements a vector store over a Typesense collection.
//
// The collection declares exactly [SpaceField], the indexed string content, the
// string metadata, and embedding, an indexed float[] with a number of
// dimensions and the cosine distance. It can declare id as well. No field is
// unstored or embedded automatically.
//
// Query takes no metadata filter, and a hybrid search returns at most
// [MaxResultsPerPage] results. QueryByScan exports the ID and the metadata of
// every document, counts the bytes of the export, and then ranks the matches,
// without a snapshot.
package typesense
