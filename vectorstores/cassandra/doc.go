// Package cassandra implements a vector store over a Cassandra table that no
// other writer uses.
//
// The comment of the table is scope_cassandra_paxos: followed by
// [vectorstore.SpaceID.StorageKey]. The ID, the content, and the metadata are
// text, the ID alone is the primary key, and the embedding is a vector<float,
// N>. No vector index is used.
//
// Every write is a lightweight transaction with the consistency levels QUORUM
// and SERIAL. An ordinary write to the table can hide a later deletion that
// Cassandra reports as applied, because its timestamp comes from a client.
// Upsert fails at a document that is deleted while it is replaced.
//
// QueryByScan and DeleteMatching read every row without a snapshot, and count
// the bytes of its ID and its metadata. QueryByScan also counts the content.
// DeleteMatching fails at a document whose metadata changed after it was read.
package cassandra
