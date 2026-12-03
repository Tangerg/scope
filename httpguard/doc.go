// Package httpguard owns the policy an API adapter applies around a borrowed
// *http.Client. It is a foundation module below Core: it owns no AI
// vocabulary, so hosts outside Scope apply the same guarantees without
// inheriting model protocols.
//
// The package has four responsibilities, each with one representation:
//
//   - Addressing: [Endpoint], [Origin], [ParseBaseURL], and [PathSegment] admit
//     configured URLs and encode resource paths, so a credential can never
//     travel in a URL and a path value cannot climb to its parent.
//   - Egress: [New], [Restrict], and [NewDeliveryClient] copy the host's client
//     and confine every request and redirect to authorized destinations,
//     refusing HTTPS downgrades and stripping credentials where configured.
//     The host keeps its transport, cookie jar, retries, and authentication.
//   - Response limits: [ResponseBodyLimit], [ResponseBudget], and [FrameLimit]
//     admit response bytes as they are read, per document, per server-sent
//     event, or across the pages of one operation.
//   - Failure evidence: [ResponseError] is the one representation of a failed
//     HTTP response. It keeps the status, request identifier, and headers such
//     as Retry-After, never the remote body.
//
// Package restapi composes these guarantees with resty for adapters that call
// a REST API without a provider SDK.
package httpguard
