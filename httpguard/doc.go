// Package httpguard restricts where an HTTP client sends requests and how much
// of a response it reads, for adapters that call a provider's API with a client
// of the host. The host keeps its transport, cookie jar, retries, and
// authentication.
package httpguard
