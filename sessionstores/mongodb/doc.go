// Package mongodb stores history as immutable append documents in MongoDB
// transactions with snapshot reads, primary routing, and majority commits; a
// deployment without transactions fails rather than falling back to InsertMany.
//
// A permanent conversation gate serializes appends and closure, and reads and
// listing lock it before observing messages. Listing checks each gate in its own
// transaction, so it is not a global snapshot. Receipts of an open conversation
// must not be removed by TTL or external retention.
package mongodb
