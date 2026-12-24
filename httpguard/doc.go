// Package httpguard restricts where an HTTP client sends requests and how much
// of a response it reads, for adapters that call a provider's API with a client
// of the host. The host keeps its transport, cookie jar, retries, and
// authentication.
//
// The error of a call is a [RequestError], a [TransportError], or a
// [ResponseError]. Its method Sent reports whether the provider can have
// received a request, and its method Answered whether the provider answered that
// the call failed. [Attempts] finds that out for an SDK, which hides the
// requests it sends again.
package httpguard
