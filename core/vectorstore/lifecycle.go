package vectorstore

// Closer is implemented only by a store that created a resource of its own. A
// store never closes a client, session, or pool it was given.
type Closer interface {
	// Close makes the store unusable. A second call is not guaranteed to
	// succeed.
	Close() error
}
