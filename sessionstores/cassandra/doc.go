// Package cassandra stores history through a caller-owned gocql session.
// InitializeSchema creates the table in an existing keyspace.
//
// Each conversation is one partition holding a permanent gate and immutable
// append rows, so a conditional batch advances the gate and publishes a message
// batch with its receipt together. Writes use SERIAL Paxos and QUORUM commits
// regardless of session defaults and disable TTL, so a table default cannot
// expire append identity or closure.
package cassandra
