// Package cassandra implements a session store over a Cassandra table.
//
// [StoreConfig.InitializeSchema] creates the table, but not its keyspace. A
// conversation is one partition. Whatever the defaults of the [Session] and the
// table are, the store uses the consistencies QUORUM and SERIAL, and its rows
// never expire.
package cassandra
