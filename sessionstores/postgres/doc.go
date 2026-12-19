// Package postgres stores history in a UTF-8 database through a caller-owned pgx pool.
//
// Each append stores a canonical JSON array as TEXT to preserve number
// spellings, escaped NULs and the exact tool argument strings in the Core wire.
// A direct append carries an append ID. A managed turn references its completed
// append by the end of its message range. Both project the digest from that row.
//
// InitializeSchema creates the conversation, append and turn tables. Direct
// appends and managed turns lock the same conversation row with SELECT FOR
// UPDATE. A turn references the last append it observed, or NULL for an
// empty history. Its accepted intent, coverage and summary remain fixed
// across compactions.
package postgres
