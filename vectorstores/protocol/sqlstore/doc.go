// Package sqlstore implements a vector store over SQL databases that rank the
// rows of a plain table. An adapter supplies the [Table] and its [Dialect].
//
// Upsert checks the whole batch and then writes one row at a time. Query takes
// no metadata filter. QueryByScan and DeleteMatching read the table in ID order
// in one transaction, and count the bytes of the ID and the metadata of each
// row. DeleteMatching deletes every match or none.
package sqlstore
