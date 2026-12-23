// Package mongodb implements a session store over a MongoDB collection.
//
// The deployment must support transactions, which NewStore does not check. Read
// and Conversations lock a conversation by writing to its document, so they
// need permission to write.
package mongodb
