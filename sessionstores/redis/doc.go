// Package redis implements a session store over Redis 7 or later.
//
// The keys of a conversation share a hash tag, so a cluster works as well. One
// of them is a hash with the receipts of the conversation and whether it is
// closed. It never expires, and Redis must neither evict nor lose it.
package redis
