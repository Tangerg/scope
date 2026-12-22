// Package cassandra stores precomputed vectors in an exclusively owned Cassandra
// table. NewStore verifies the Paxos protocol and SpaceID marker in the table
// comment, the vector<float,N> width, and a single-column primary key.
//
// Every mutation is a QUORUM, SERIAL Paxos write with a server timestamp. Ordinary
// CQL writes cannot share the table, because a future client timestamp can
// override a conditional deletion that Cassandra reported as applied; NewStore
// rejects a table whose comment does not declare this protocol. Upsert inserts or
// replaces each row conditionally and never retries a row deleted in between.
//
// The table has no vector index. QueryByScan has Cassandra score every row in the
// scanning statement and charges each row's ID, metadata JSON, and content;
// DeleteMatching reads and charges only IDs and metadata. Neither has a
// collection snapshot. Conditional deletion compares the metadata the predicate
// evaluated, so it cannot delete a row whose metadata was since replaced.
// DeleteIDs succeeds for missing IDs.
package cassandra
